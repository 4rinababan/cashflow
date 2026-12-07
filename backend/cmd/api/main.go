// Command api runs the Catetin HTTP API.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"catetin-backend/internal/admin"
	"catetin-backend/internal/ai"
	"catetin-backend/internal/auth"
	"catetin-backend/internal/config"
	"catetin-backend/internal/ledger"
	"catetin-backend/internal/notifications"
	"catetin-backend/internal/passkey"
	"catetin-backend/internal/passwordreset"
	"catetin-backend/internal/platform/db"
	"catetin-backend/internal/receipts"
	"catetin-backend/internal/receiptstore"
	"catetin-backend/internal/reports"
	"catetin-backend/internal/server"
	"catetin-backend/internal/signup"
	"catetin-backend/internal/users"
	"catetin-backend/internal/webpush"
	"catetin-backend/internal/whatsapp"
	"catetin-backend/internal/workspaces"
)

func main() {
	if err := run(); err != nil {
		slog.Error("fatal startup error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}
	defer pool.Close()

	if err := db.Migrate(ctx, pool, os.DirFS("migrations")); err != nil {
		return fmt.Errorf("run migrations: %w", err)
	}
	slog.Info("migrations applied")

	signingKey := cfg.JWTSigningKey
	if signingKey == "" {
		// Only reachable in development — config.Load requires a real key
		// otherwise. Ephemeral: every restart invalidates existing access
		// tokens. Fine for local dev, never for a shared/production server.
		generated, err := auth.GenerateSigningKey()
		if err != nil {
			return fmt.Errorf("generate development signing key: %w", err)
		}
		signingKey = generated
		slog.Warn("JWT_SIGNING_KEY not set — using an ephemeral development-only key; tokens will not survive a restart")
	}

	tokenIssuer := auth.NewTokenIssuer(signingKey)
	userStore := users.NewPostgresStore(pool)
	authService := auth.NewService(
		userStore,
		auth.NewPostgresRefreshTokenStore(pool),
		tokenIssuer,
	)

	// Receipt photo storage (R2) is optional: without it the ledger rejects
	// receiptPhotoId and the receipt URL route is not registered.
	var photoAttacher ledger.PhotoAttacher
	var receiptURLs ledger.ReceiptURLs
	var receiptPhotos receipts.PhotoSaver
	var photoStore *receiptstore.Service
	if cfg.R2Enabled() {
		objects, err := receiptstore.NewR2ObjectStore(ctx, cfg.R2AccountID, cfg.R2AccessKeyID, cfg.R2SecretAccessKey, cfg.R2Bucket)
		if err != nil {
			return fmt.Errorf("init receipt object store: %w", err)
		}
		photoStore = receiptstore.NewService(objects, receiptstore.NewPostgresStore(pool), time.Now)
		photoAttacher = photoAttacherAdapter{photoStore}
		receiptURLs = receiptURLAdapter{photoStore}
		receiptPhotos = receiptPhotoSaver{photoStore}
	} else {
		slog.Warn("R2_* not fully set — receipt photos are disabled")
	}

	ledgerService := ledger.NewService(
		ledger.NewPostgresAccountStore(pool),
		ledger.NewPostgresCategoryStore(pool),
		ledger.NewPostgresTransactionStore(pool),
		photoAttacher,
	)

	workspaceService := workspaces.NewService(
		workspaces.NewPostgresWorkspaceStore(pool),
		workspaces.NewPostgresMemberStore(pool),
		workspaces.NewPostgresInviteStore(pool),
	)

	linkService := whatsapp.NewLinkService(whatsapp.NewPostgresLinkStore(pool), userStore, workspaceService, ledgerService, time.Now)

	// Every new user gets a personal workspace automatically (solo use needs
	// no extra setup), seeded with the default category set and one IDR
	// "Kas" account. Their signup phone, already proven over WhatsApp, is
	// then linked to that account so they can record by chat right away.
	// Sharing beyond it is opt-in via a workspace invite (internal/workspaces).
	authService.SetAfterRegister(func(ctx context.Context, u users.User) {
		ws, err := workspaceService.CreatePersonalWorkspace(ctx, u.ID, u.DisplayName)
		if err != nil {
			slog.Error("create personal workspace failed", "user_id", u.ID, "error", err)
			return
		}
		if err := ledgerService.SeedDefaultCategories(ctx, ws.ID, u.ID); err != nil {
			slog.Error("seed default categories failed", "workspace_id", ws.ID, "error", err)
		}
		acc, err := ledgerService.CreateAccount(ctx, ws.ID, u.ID, "Kas", "IDR")
		if err != nil {
			slog.Error("create default account failed", "workspace_id", ws.ID, "error", err)
			return
		}
		if _, err := linkService.CreateActive(ctx, u.Phone, u.ID, ws.ID, acc.ID); err != nil {
			slog.Error("link signup phone to whatsapp failed", "user_id", u.ID, "error", err)
		}
	})

	var passkeyService *passkey.Service
	if cfg.WebAuthnRPID != "" {
		origins := append(append([]string{}, cfg.WebAuthnOrigins...), cfg.AndroidOrigins()...)
		passkeyService, err = passkey.NewService(passkey.Config{RPID: cfg.WebAuthnRPID, Origins: origins},
			passkey.NewPostgresStore(pool), userStore, authService, time.Now)
		if err != nil {
			return fmt.Errorf("init passkeys: %w", err)
		}
	} else {
		slog.Warn("WEBAUTHN_RP_ID not set — passkey routes will return 503")
	}

	signupService := signup.NewService(signup.NewPostgresStore(pool), authService, userStore, cfg.SignupWhatsAppNumber, time.Now)
	resetService := passwordreset.NewService(passwordreset.NewPostgresStore(pool), userStore, authService, cfg.SignupWhatsAppNumber, time.Now)
	if cfg.SignupWhatsAppNumber == "" {
		slog.Warn("SIGNUP_WHATSAPP_NUMBER not set — POST /auth/signup/start will return 503")
	}
	authService.SetBeforeDeleteAccount(workspaceService.RemoveUserFromAllWorkspaces)

	// Vision chain: Workers AI first (when an account is configured), Gemini
	// as fallback. Gemini alone when Workers AI is not configured. The text
	// chain (Workers AI text model + Gemini) is built with the WhatsApp worker.
	gemini := ai.NewOpenAICompatible("gemini", cfg.AIEndpoint, cfg.AIAPIKey, cfg.AIModel, nil)
	visionProviders := []ai.Chat{gemini}
	if cfg.WorkersAIAccountID != "" {
		visionBase := cfg.WorkersAIVisionEndpoint
		if visionBase == "" {
			visionBase = "https://api.cloudflare.com/client/v4/accounts/" + cfg.WorkersAIAccountID + "/ai"
		}
		workersVision := ai.NewWorkersAIRun("workers-ai-vision", visionBase, cfg.WorkersAIAPIToken, cfg.WorkersAIVisionModel, nil)
		visionProviders = []ai.Chat{workersVision, gemini}
	}
	visionChain := ai.NewChain(visionProviders...)

	var receiptOpts []receipts.Option
	if receiptPhotos != nil {
		receiptOpts = append(receiptOpts, receipts.WithPhotos(receiptPhotos, membershipAdapter{workspaceService}))
	}
	receiptService := receipts.NewService(
		receipts.NewAIScanner(visionChain),
		receipts.NewPostgresScanStore(pool),
		cfg.ReceiptScanDailyLimitPerUser,
		receiptOpts...,
	)
	if cfg.AIAPIKey == "" && cfg.WorkersAIAPIToken == "" {
		slog.Warn("AI_API_KEY and WORKERS_AI_API_TOKEN not set — POST /receipts/scan will return 503 until it is configured")
	}

	reportsService := reports.NewService(reports.NewPostgresStore(pool))

	// Broadcasts: always served to users; pushed to browsers only when VAPID
	// keys are configured.
	notificationStore := notifications.NewPostgresStore(pool)
	var pushDispatcher *notifications.Dispatcher
	var webPushPublicKey string
	if cfg.WebPushEnabled() {
		vapid, err := webpush.NewVAPID(cfg.VAPIDPrivateKey, cfg.VAPIDPublicKey, cfg.VAPIDSubject)
		if err != nil {
			return fmt.Errorf("web push: %w", err)
		}
		pushDispatcher = notifications.NewDispatcher(notificationStore, webpush.NewSender(vapid))
		webPushPublicKey = vapid.PublicKey()
	} else {
		slog.Warn("VAPID_* not set — broadcasts show in the app but are not pushed to browsers")
	}

	var adminService *admin.Service
	var whatsappAdmin *admin.WhatsAppHandler
	var broadcastAdmin *admin.BroadcastHandler
	if cfg.AdminUser != "" && cfg.AdminPassword != "" {
		gaweanPool, err := admin.ConnectGawean(ctx, cfg.GaweanDatabaseURL)
		if err != nil {
			slog.Error("connect to gawean-management database failed — admin dashboard will show it as not connected", "error", err)
			gaweanPool = nil
		}
		adminService = admin.NewService(pool, gaweanPool, cfg.AdminErrorLogPath)
		whatsappAdmin = admin.NewWhatsAppHandler(admin.WhatsAppDeps{
			Links: linkService, Users: userStore, Workspaces: workspaceService, Accounts: ledgerService, Usage: adminService,
		})
		var dispatcher admin.BroadcastDispatcher
		if pushDispatcher != nil {
			dispatcher = pushDispatcher
		}
		broadcastAdmin = admin.NewBroadcastHandler(adminService, dispatcher)
	} else {
		slog.Warn("ADMIN_USER/ADMIN_PASSWORD not set — the /admin dashboard is disabled")
	}

	// Background jobs run on ctx and are waited for on shutdown.
	var background sync.WaitGroup
	var whatsappWebhook http.Handler
	if cfg.WhatsAppEnabled() {
		inbound := whatsapp.NewPostgresInboundStore(pool)
		whatsappWebhook = whatsapp.WebhookHandler(inbound, cfg.KirimdevWebhookSecrets, time.Now)
		kirimdev := whatsapp.NewKirimdevClient(cfg.KirimdevAPIKey, cfg.KirimdevPhoneNumberID, &http.Client{Timeout: 30 * time.Second})

		// Text chain: Workers AI text model first when configured, Gemini as
		// fallback. Both chains report the serving provider for ai_usage.
		textProviders := []ai.Chat{gemini}
		if cfg.WorkersAIAccountID != "" {
			workersText := ai.NewOpenAICompatible("workers-ai-text", "https://api.cloudflare.com/client/v4/accounts/"+cfg.WorkersAIAccountID+"/ai/v1", cfg.WorkersAIAPIToken, cfg.WorkersAITextModel, nil)
			textProviders = []ai.Chat{workersText, gemini}
		}
		var waPhotos whatsapp.PhotoSaver = photoStorageDisabled{}
		if photoStore != nil {
			waPhotos = receiptPhotoSaver{photoStore}
		}
		sessions := whatsapp.NewPostgresSessionStore(pool)
		engine := whatsapp.NewEngine(
			whatsapp.RecordProvider(ai.NewChain(textProviders...)),
			sessions,
			ledgerService,
			receipts.NewAIScanner(whatsapp.RecordProvider(visionChain)),
			waPhotos,
			kirimdev,
			cfg.WAAutopostMinConfidence,
			time.Now,
		)
		worker := whatsapp.NewWorker(inbound, linkService, userStore, engine, kirimdev,
			whatsapp.NewPostgresUsageStore(pool), sessions, cfg.WADailyTextLimit, cfg.WADailyPhotoLimit, time.Now)
		worker.SetSignupVerifier(signupService)
		worker.SetResetVerifier(resetService)
		background.Add(1)
		go func() {
			defer background.Done()
			worker.Run(ctx)
		}()
		slog.Info("whatsapp worker started")
	}
	if photoStore != nil {
		background.Add(1)
		go func() {
			defer background.Done()
			sweepReceiptPhotos(ctx, photoStore)
		}()
	}

	srv := server.New(cfg.Port, server.Deps{
		Pinger:            pool,
		AuthService:       authService,
		SignupService:     signupService,
		PasswordReset:     resetService,
		PasskeyService:    passkeyService,
		TokenIssuer:       tokenIssuer,
		LedgerService:     ledgerService,
		ReceiptService:    receiptService,
		ReportsService:    reportsService,
		WorkspaceService:  workspaceService,
		ReceiptURLs:       receiptURLs,
		AdminService:      adminService,
		AdminUser:         cfg.AdminUser,
		AdminPassword:     cfg.AdminPassword,
		WhatsAppAdmin:     whatsappAdmin,
		BroadcastAdmin:    broadcastAdmin,
		Notifications:     notificationStore,
		WebPushPublicKey:  webPushPublicKey,
		WhatsAppWebhook:   whatsappWebhook,
		TrustedProxies:    cfg.TrustedProxyCIDRs,
		AndroidCertSHA256: cfg.AndroidCertSHA256,
	})

	errCh := make(chan error, 1)
	go func() {
		slog.Info("listening", "port", cfg.Port, "env", cfg.Env)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- fmt.Errorf("serve: %w", err)
		}
	}()

	var serveErr error
	select {
	case <-ctx.Done():
		slog.Info("shutdown signal received")
	case serveErr = <-errCh:
	}
	// Shutdown order (also when serving failed):
	//  1. stop() cancels ctx: the WhatsApp worker claims nothing new and its
	//     in-flight engine work is cancelled (the row goes back to pending); a
	//     reply already computed is still sent and its row settled, which takes
	//     at most whatsapp.FinishBudget (44s); the photo sweep stops.
	//  2. Wait for those goroutines for backgroundStopBudget (FinishBudget plus
	//     10s for the cancelled work to unwind), so the deferred pool.Close
	//     never runs under an in-flight message.
	//  3. srv.Shutdown gets its own 10s.
	// The container's stop grace period must exceed their sum (about 64s).
	stop()
	backgroundStopBudget := whatsapp.FinishBudget + 10*time.Second
	waitCtx, cancelWait := context.WithTimeout(context.Background(), backgroundStopBudget)
	defer cancelWait()
	waitBackground(waitCtx, &background)
	if pushDispatcher != nil {
		pushDispatcher.Wait() // bounded: each dispatch has its own 5-minute timeout
	}
	if serveErr != nil {
		return serveErr
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// waitBackground waits for wg until ctx ends.
func waitBackground(ctx context.Context, wg *sync.WaitGroup) {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		slog.Warn("background jobs did not stop before the shutdown deadline")
	}
}

// sweepReceiptPhotos runs receiptstore Sweep every 10 minutes until ctx is
// done. Errors are logged; the next tick retries.
func sweepReceiptPhotos(ctx context.Context, photos *receiptstore.Service) {
	tick := time.NewTicker(10 * time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if _, err := photos.Sweep(ctx); err != nil && ctx.Err() == nil {
				slog.Error("receipt photo sweep failed", "error", err)
			}
		}
	}
}

// photoStorageDisabled stands in for receipt storage when R2 is not
// configured: the engine answers a WhatsApp photo with its "try again
// later" reply instead of failing the message.
type photoStorageDisabled struct{}

func (photoStorageDisabled) Save(context.Context, string, string, string, []byte) (string, error) {
	return "", errors.New("receipt photo storage is not configured")
}

// receiptURLAdapter lets the ledger depend on its own ReceiptURLs interface
// while receiptstore keeps its own error values: a missing photo becomes the
// ledger's ErrNotFound (a 404).
type receiptURLAdapter struct{ svc *receiptstore.Service }

func (a receiptURLAdapter) URLForTransaction(ctx context.Context, workspaceID, txID string) (string, time.Time, error) {
	url, expires, err := a.svc.URLForTransaction(ctx, workspaceID, txID)
	if errors.Is(err, receiptstore.ErrNotFound) {
		return "", time.Time{}, ledger.ErrNotFound
	}
	return url, expires, err
}

// photoAttacherAdapter keeps ledger independent of receiptstore: only
// photo-state errors (unknown or already attached) become the ledger's
// ErrInvalidReceiptPhoto; infrastructure errors pass through untouched so
// they surface as 500s.
type photoAttacherAdapter struct{ svc *receiptstore.Service }

func (a photoAttacherAdapter) CheckAttachable(ctx context.Context, workspaceID, photoID string) error {
	err := a.svc.CheckAttachable(ctx, workspaceID, photoID)
	if errors.Is(err, receiptstore.ErrNotFound) || errors.Is(err, receiptstore.ErrAlreadyAttached) {
		return ledger.ErrInvalidReceiptPhoto
	}
	return err
}

func (a photoAttacherAdapter) Attach(ctx context.Context, workspaceID, photoID, txID string) error {
	return a.svc.Attach(ctx, workspaceID, photoID, txID)
}

// receiptPhotoSaver lets receipts depend on its own PhotoSaver interface and
// only need the stored photo's id.
type receiptPhotoSaver struct{ svc *receiptstore.Service }

func (a receiptPhotoSaver) Save(ctx context.Context, workspaceID, userID, source string, image []byte) (string, error) {
	photo, err := a.svc.Save(ctx, workspaceID, userID, source, image)
	if err != nil {
		return "", err
	}
	return photo.ID, nil
}

// membershipAdapter maps "not a member" to the receipts package's own error
// (a 403); infrastructure errors pass through and fail closed as 500s.
type membershipAdapter struct{ svc *workspaces.Service }

func (a membershipAdapter) RequireMembership(ctx context.Context, workspaceID, userID string) error {
	_, err := a.svc.RequireMembership(ctx, workspaceID, userID)
	if errors.Is(err, workspaces.ErrNotFound) {
		return receipts.ErrNotWorkspaceMember
	}
	return err
}
