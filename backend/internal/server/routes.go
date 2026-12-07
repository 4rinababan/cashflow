package server

import (
	"net/http"
	"net/netip"

	"golang.org/x/time/rate"

	"catetin-backend/internal/admin"
	"catetin-backend/internal/auth"
	"catetin-backend/internal/ledger"
	"catetin-backend/internal/notifications"
	"catetin-backend/internal/passkey"
	"catetin-backend/internal/passwordreset"
	"catetin-backend/internal/receipts"
	"catetin-backend/internal/reports"
	"catetin-backend/internal/signup"
	"catetin-backend/internal/workspaces"
)

// Deps are the dependencies NewRouter needs to wire up every route.
type Deps struct {
	Pinger        Pinger
	AuthService   *auth.Service
	SignupService *signup.Service
	// PasswordReset is the forgotten-password flow ("RESET <code>" over
	// WhatsApp).
	PasswordReset    *passwordreset.Service
	TokenIssuer      *auth.TokenIssuer
	LedgerService    *ledger.Service
	ReceiptService   *receipts.Service
	ReportsService   *reports.Service
	WorkspaceService *workspaces.Service
	// ReceiptURLs is nil when receipt storage (R2) is not configured; the
	// receipt route is then not registered and answers 404.
	ReceiptURLs ledger.ReceiptURLs
	// AdminService is nil when the admin dashboard is not configured
	// (ADMIN_USER/ADMIN_PASSWORD unset) — NewRouter skips registering
	// /admin entirely in that case, rather than serving it unauthenticated.
	AdminService  *admin.Service
	AdminUser     string
	AdminPassword string
	// WhatsAppAdmin is the number-link admin page; nil skips its routes.
	WhatsAppAdmin *admin.WhatsAppHandler
	// BroadcastAdmin is the broadcast admin page; nil skips its routes.
	BroadcastAdmin *admin.BroadcastHandler
	// Notifications serves broadcasts to users; nil skips its routes.
	Notifications notifications.Store
	// WebPushPublicKey is the VAPID public key; empty means Web Push is off.
	WebPushPublicKey string
	// WhatsAppWebhook is nil when the WhatsApp channel is not configured; the
	// POST /webhooks/kirimdev route is then not registered.
	WhatsAppWebhook http.Handler
	// TrustedProxies are the reverse proxies whose X-Forwarded-For is
	// believed when rate limiting by client IP. Empty: RemoteAddr only.
	TrustedProxies []netip.Prefix
	// PasskeyService is nil when WEBAUTHN_RP_ID is unset; the passkey routes
	// then answer 503.
	PasskeyService *passkey.Service
	// AndroidCertSHA256 are the app's signing-certificate fingerprints for
	// /.well-known/assetlinks.json; empty leaves that route unregistered.
	AndroidCertSHA256 []string
}

// NewRouter builds the full request handler: routes wrapped in the standard
// middleware chain. Keep it a flat list here as long as it stays readable;
// split into per-feature route files only once it doesn't.
func NewRouter(deps Deps) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", healthHandler)
	mux.HandleFunc("GET /readyz", readyHandler(deps.Pinger))
	mux.Handle("GET /metrics", MetricsHandler())

	// A stricter, dedicated limiter for register/login (2/min sustained, a
	// burst of 5) — Phase 7 hardening against credential-stuffing/signup-spam
	// bots, which target exactly these two endpoints. General traffic gets
	// the much looser default below.
	ips := clientIPResolver{trusted: deps.TrustedProxies}
	authLimiter := newIPRateLimiter(rate.Limit(2.0/60.0), 5)
	// Signup proves the phone by a "DAFTAR <code>" WhatsApp message (see
	// internal/signup). Complete is the app's poll, guarded by a 256-bit
	// secret, so it only gets the general limiter.
	mux.Handle("POST /auth/signup/start", withRateLimit(authLimiter, ips, signup.StartHandler(deps.SignupService)))
	mux.Handle("POST /auth/signup/complete", signup.CompleteHandler(deps.SignupService))
	mux.Handle("POST /auth/login", withRateLimit(authLimiter, ips, auth.LoginHandler(deps.AuthService)))
	mux.HandleFunc("POST /auth/refresh", auth.RefreshHandler(deps.AuthService))
	// A forgotten password is reset the same way: "RESET <code>" from the
	// number (internal/passwordreset); complete is the app's poll.
	mux.Handle("POST /auth/password-reset/start", withRateLimit(authLimiter, ips, passwordreset.StartHandler(deps.PasswordReset)))
	mux.Handle("POST /auth/password-reset/complete", passwordreset.CompleteHandler(deps.PasswordReset))

	requireAuth := auth.RequireAuth(deps.TokenIssuer)
	// Changing the password checks the current one, so it is limited like a
	// login against guessing with a stolen access token.
	mux.Handle("POST /auth/password", withRateLimit(authLimiter, ips, requireAuth(auth.ChangePasswordHandler(deps.AuthService))))
	mux.Handle("POST /auth/logout", requireAuth(auth.LogoutHandler(deps.AuthService)))
	mux.Handle("GET /auth/me", requireAuth(auth.MeHandler(deps.AuthService)))
	mux.Handle("DELETE /auth/me", requireAuth(auth.DeleteMeHandler(deps.AuthService)))

	// Passkeys: a signed-in user adds or removes them; signing in with one
	// is public and shares the strict auth limiter.
	mux.Handle("POST /auth/passkeys/register/begin", requireAuth(passkey.BeginRegistrationHandler(deps.PasskeyService)))
	mux.Handle("POST /auth/passkeys/register/finish", requireAuth(passkey.FinishRegistrationHandler(deps.PasskeyService)))
	mux.Handle("GET /auth/passkeys", requireAuth(passkey.ListHandler(deps.PasskeyService)))
	mux.Handle("DELETE /auth/passkeys/{id}", requireAuth(passkey.DeleteHandler(deps.PasskeyService)))
	mux.Handle("POST /auth/passkeys/login/begin", withRateLimit(authLimiter, ips, passkey.BeginLoginHandler(deps.PasskeyService)))
	mux.Handle("POST /auth/passkeys/login/finish", withRateLimit(authLimiter, ips, passkey.FinishLoginHandler(deps.PasskeyService)))
	if len(deps.AndroidCertSHA256) > 0 {
		mux.Handle("GET /.well-known/assetlinks.json", assetLinksHandler(deps.AndroidCertSHA256))
	}

	// Workspace management itself — create/list/rename, membership, invites.
	// Each handler resolves and verifies the {id} workspace itself (owner vs.
	// member checks vary per action), so these only need requireAuth, not the
	// membership middleware below.
	mux.Handle("POST /workspaces", requireAuth(workspaces.CreateWorkspaceHandler(deps.WorkspaceService)))
	mux.Handle("GET /workspaces", requireAuth(workspaces.ListWorkspacesHandler(deps.WorkspaceService)))
	mux.Handle("PATCH /workspaces/{id}", requireAuth(workspaces.UpdateWorkspaceHandler(deps.WorkspaceService)))
	mux.Handle("GET /workspaces/{id}/members", requireAuth(workspaces.ListMembersHandler(deps.WorkspaceService)))
	mux.Handle("DELETE /workspaces/{id}/members/{userId}", requireAuth(workspaces.RemoveMemberHandler(deps.WorkspaceService)))
	mux.Handle("POST /workspaces/{id}/invites", requireAuth(workspaces.InviteMemberHandler(deps.WorkspaceService)))
	mux.Handle("GET /workspaces/invites", requireAuth(workspaces.ListMyInvitesHandler(deps.WorkspaceService)))
	mux.Handle("POST /workspaces/invites/{inviteId}/accept", requireAuth(workspaces.AcceptInviteHandler(deps.WorkspaceService)))

	// Ledger/reports routes are nested under a workspace and additionally
	// require the caller to be a member of it (requireMembership), which
	// injects the workspace ID that every handler below scopes by.
	requireMembership := workspaces.RequireMembership(deps.WorkspaceService)
	inWorkspace := func(h http.Handler) http.Handler { return requireAuth(requireMembership(h)) }

	mux.Handle("POST /workspaces/{workspaceId}/accounts", inWorkspace(ledger.CreateAccountHandler(deps.LedgerService)))
	mux.Handle("GET /workspaces/{workspaceId}/accounts", inWorkspace(ledger.ListAccountsHandler(deps.LedgerService)))
	mux.Handle("GET /workspaces/{workspaceId}/accounts/{id}", inWorkspace(ledger.GetAccountHandler(deps.LedgerService)))
	mux.Handle("PATCH /workspaces/{workspaceId}/accounts/{id}", inWorkspace(ledger.UpdateAccountHandler(deps.LedgerService)))
	mux.Handle("DELETE /workspaces/{workspaceId}/accounts/{id}", inWorkspace(ledger.DeleteAccountHandler(deps.LedgerService)))

	mux.Handle("POST /workspaces/{workspaceId}/categories", inWorkspace(ledger.CreateCategoryHandler(deps.LedgerService)))
	mux.Handle("GET /workspaces/{workspaceId}/categories", inWorkspace(ledger.ListCategoriesHandler(deps.LedgerService)))
	mux.Handle("PATCH /workspaces/{workspaceId}/categories/{id}", inWorkspace(ledger.UpdateCategoryHandler(deps.LedgerService)))
	mux.Handle("DELETE /workspaces/{workspaceId}/categories/{id}", inWorkspace(ledger.DeleteCategoryHandler(deps.LedgerService)))

	mux.Handle("POST /workspaces/{workspaceId}/transactions", inWorkspace(ledger.CreateTransactionHandler(deps.LedgerService)))
	mux.Handle("GET /workspaces/{workspaceId}/transactions", inWorkspace(ledger.ListTransactionsHandler(deps.LedgerService)))
	mux.Handle("GET /workspaces/{workspaceId}/transactions/{id}", inWorkspace(ledger.GetTransactionHandler(deps.LedgerService)))
	mux.Handle("PATCH /workspaces/{workspaceId}/transactions/{id}", inWorkspace(ledger.UpdateTransactionHandler(deps.LedgerService)))
	mux.Handle("DELETE /workspaces/{workspaceId}/transactions/{id}", inWorkspace(ledger.DeleteTransactionHandler(deps.LedgerService)))
	if deps.ReceiptURLs != nil {
		mux.Handle("GET /workspaces/{workspaceId}/transactions/{id}/receipt", inWorkspace(ledger.ReceiptURLHandler(deps.LedgerService, deps.ReceiptURLs)))
	}

	mux.Handle("GET /workspaces/{workspaceId}/reports/summary", inWorkspace(reports.SummaryHandler(deps.ReportsService)))
	mux.Handle("GET /workspaces/{workspaceId}/reports/by-category", inWorkspace(reports.ByCategoryHandler(deps.ReportsService)))
	mux.Handle("GET /workspaces/{workspaceId}/reports/monthly-trend", inWorkspace(reports.MonthlyTrendHandler(deps.ReportsService)))

	// Receipt scanning stays scoped by the calling user, not a workspace: its
	// rate limiting is per-user by design (docs/adr/0002-ai-receipt-scanning.md)
	// and it never writes a transaction itself, so it needs no workspace at all.
	mux.Handle("POST /receipts/scan", requireAuth(receipts.ScanHandler(deps.ReceiptService)))

	// Internal operator dashboard (Phase 9d) — HTTP Basic Auth, never linked
	// from anything public. Only registered when actually configured, so a
	// deployment that hasn't set ADMIN_USER/ADMIN_PASSWORD doesn't
	// accidentally serve it wide open under a guessable path.
	if deps.AdminService != nil && deps.AdminUser != "" && deps.AdminPassword != "" {
		// Its own per-IP limit (20/min sustained, burst 20), checked before the
		// password, so Basic Auth cannot be guessed at the general 10/sec rate.
		// Every admin response, 401 and 429 included, gets the admin headers.
		adminLimiter := newIPRateLimiter(rate.Limit(20.0/60.0), 20)
		basicAuth := admin.RequireBasicAuth(deps.AdminUser, deps.AdminPassword)
		requireAdmin := func(h http.Handler) http.Handler {
			return admin.SecureHeaders(withRateLimit(adminLimiter, ips, basicAuth(h)))
		}
		mux.Handle("GET /admin", requireAdmin(admin.DashboardHandler(deps.AdminService)))
		mux.Handle("GET /admin/api/stats", requireAdmin(admin.StatsAPIHandler(deps.AdminService)))
		mux.Handle("GET /admin/users", requireAdmin(admin.UsersPage(deps.AdminService)))
		mux.Handle("GET /admin/users/{id}", requireAdmin(admin.UserDetailPage(deps.AdminService)))
		mux.Handle("GET /admin/ai", requireAdmin(admin.AIPage(deps.AdminService)))
		if h := deps.BroadcastAdmin; h != nil {
			mux.Handle("GET /admin/broadcasts", requireAdmin(h.List()))
			mux.Handle("GET /admin/broadcasts/new", requireAdmin(h.New()))
			mux.Handle("POST /admin/broadcasts", requireAdmin(h.Create()))
			mux.Handle("GET /admin/broadcasts/{id}", requireAdmin(h.View()))
			mux.Handle("GET /admin/broadcasts/{id}/image", requireAdmin(h.Image()))
			mux.Handle("POST /admin/broadcasts/{id}/send", requireAdmin(h.Send()))
			mux.Handle("POST /admin/broadcasts/{id}/delete", requireAdmin(h.Delete()))
		}
		if h := deps.WhatsAppAdmin; h != nil {
			mux.Handle("GET /admin/whatsapp", requireAdmin(h.Page()))
			mux.Handle("POST /admin/whatsapp/links", requireAdmin(h.CreateLink()))
			mux.Handle("POST /admin/whatsapp/links/{id}/renew", requireAdmin(h.Renew()))
			mux.Handle("POST /admin/whatsapp/links/{id}/deactivate", requireAdmin(h.Deactivate()))
		}
	}

	// Broadcasts for the signed-in user, their image (public: push
	// notifications load it without a token) and Web Push subscriptions.
	if store := deps.Notifications; store != nil {
		mux.Handle("GET /notifications", requireAuth(notifications.ListHandler(store)))
		mux.Handle("GET /notifications/popup", requireAuth(notifications.PopupHandler(store)))
		mux.Handle("POST /notifications/read-all", requireAuth(notifications.ReadAllHandler(store)))
		mux.Handle("POST /notifications/{id}/read", requireAuth(notifications.ReadHandler(store)))
		mux.Handle("GET /broadcast-images/{id}", notifications.ImageHandler(store))
		mux.Handle("GET /push/web/key", notifications.PushKeyHandler(deps.WebPushPublicKey))
		mux.Handle("POST /push/web/subscriptions", requireAuth(notifications.SubscribeHandler(store)))
		mux.Handle("DELETE /push/web/subscriptions", requireAuth(notifications.UnsubscribeHandler(store)))
	}

	// KirimDev webhook: no JWT, authenticated by its HMAC signature inside the
	// handler. Only registered when WhatsApp is configured.
	if deps.WhatsAppWebhook != nil {
		mux.Handle("POST /webhooks/kirimdev", deps.WhatsAppWebhook)
	}

	// A much looser general limit (10/sec, burst 20 per IP) across every
	// route, on top of the stricter one above — a backstop against generic
	// abuse/runaway clients, not meant to bother a real user of the app.
	generalLimiter := newIPRateLimiter(10, 20)
	return withMiddleware(withRateLimit(generalLimiter, ips, mux))
}
