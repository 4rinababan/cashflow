// Command api runs the Cashflow HTTP API.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"cashflow-backend/internal/admin"
	"cashflow-backend/internal/ai"
	"cashflow-backend/internal/auth"
	"cashflow-backend/internal/config"
	"cashflow-backend/internal/ledger"
	"cashflow-backend/internal/mail"
	"cashflow-backend/internal/platform/db"
	"cashflow-backend/internal/receipts"
	"cashflow-backend/internal/receiptstore"
	"cashflow-backend/internal/reports"
	"cashflow-backend/internal/server"
	"cashflow-backend/internal/users"
	"cashflow-backend/internal/whatsapp"
	"cashflow-backend/internal/workspaces"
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
	if cfg.R2Enabled() {
		objects, err := receiptstore.NewR2ObjectStore(ctx, cfg.R2AccountID, cfg.R2AccessKeyID, cfg.R2SecretAccessKey, cfg.R2Bucket)
		if err != nil {
			return fmt.Errorf("init receipt object store: %w", err)
		}
		photos := receiptstore.NewService(objects, receiptstore.NewPostgresStore(pool), time.Now)
		photoAttacher = photoAttacherAdapter{photos}
		receiptURLs = receiptURLAdapter{photos}
		receiptPhotos = receiptPhotoSaver{photos}
	} else {
		slog.Warn("R2_* not fully set — receipt photos are disabled")
	}

	ledgerService := ledger.NewService(
		ledger.NewPostgresAccountStore(pool),
		ledger.NewPostgresCategoryStore(pool),
		ledger.NewPostgresTransactionStore(pool),
		photoAttacher,
	)

	var mailer mail.Mailer = mail.NoopMailer{}
	if cfg.SMTPPassword != "" {
		mailer = mail.NewSMTPMailer(mail.SMTPConfig{
			Host:        cfg.SMTPHost,
			Port:        cfg.SMTPPort,
			Username:    cfg.SMTPUsername,
			Password:    cfg.SMTPPassword,
			FromAddress: cfg.SMTPFromAddress,
			FromName:    cfg.SMTPFromName,
			ImplicitTLS: cfg.SMTPImplicitTLS,
		})
	} else {
		slog.Warn("SMTP_PASSWORD not set — workspace invite emails will only be logged, not sent")
	}

	workspaceService := workspaces.NewService(
		workspaces.NewPostgresWorkspaceStore(pool),
		workspaces.NewPostgresMemberStore(pool),
		workspaces.NewPostgresInviteStore(pool),
		mailer,
	)
	workspaceService.AppBaseURL = cfg.AppBaseURL

	// Every new user gets a personal workspace automatically (solo use needs
	// no extra setup), then it's seeded with the default category set —
	// sharing beyond it is opt-in via a workspace invite (internal/workspaces).
	authService.SetAfterRegister(func(ctx context.Context, userID, displayName string) {
		ws, err := workspaceService.CreatePersonalWorkspace(ctx, userID, displayName)
		if err != nil {
			slog.Error("create personal workspace failed", "user_id", userID, "error", err)
			return
		}
		if err := ledgerService.SeedDefaultCategories(ctx, ws.ID, userID); err != nil {
			slog.Error("seed default categories failed", "workspace_id", ws.ID, "error", err)
		}
	})
	authService.SetBeforeDeleteAccount(workspaceService.RemoveUserFromAllWorkspaces)

	// Vision chain: Workers AI first (when an account is configured), Gemini
	// as fallback. Gemini alone when Workers AI is not configured. The text
	// chain (Workers AI text model + Gemini) is built where it is first used.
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

	var adminService *admin.Service
	var whatsappAdmin *admin.WhatsAppHandler
	if cfg.AdminUser != "" && cfg.AdminPassword != "" {
		gaweanPool, err := admin.ConnectGawean(ctx, cfg.GaweanDatabaseURL)
		if err != nil {
			slog.Error("connect to gawean-management database failed — admin dashboard will show it as not connected", "error", err)
			gaweanPool = nil
		}
		adminService = admin.NewService(pool, gaweanPool, cfg.AdminErrorLogPath)
		// Fail closed: without SMTP the link service gets no mailer (never the
		// logging NoopMailer, which would print verification codes).
		var linkMailer mail.Mailer
		if cfg.SMTPPassword != "" {
			linkMailer = mailer
		} else {
			slog.Warn("SMTP_PASSWORD not set — WhatsApp number registration is disabled (503)")
		}
		linkService := whatsapp.NewLinkService(whatsapp.NewPostgresLinkStore(pool), userStore, workspaceService, ledgerService, linkMailer, time.Now)
		whatsappAdmin = admin.NewWhatsAppHandler(admin.WhatsAppDeps{
			Links: linkService, Users: userStore, Workspaces: workspaceService, Accounts: ledgerService, Usage: adminService,
		})
	} else {
		slog.Warn("ADMIN_USER/ADMIN_PASSWORD not set — the /admin dashboard is disabled")
	}

	var whatsappWebhook http.Handler
	if cfg.WhatsAppEnabled() {
		whatsappWebhook = whatsapp.WebhookHandler(whatsapp.NewPostgresInboundStore(pool), cfg.KirimdevWebhookSecrets, time.Now)
	}

	srv := server.New(cfg.Port, server.Deps{
		Pinger:           pool,
		AuthService:      authService,
		TokenIssuer:      tokenIssuer,
		LedgerService:    ledgerService,
		ReceiptService:   receiptService,
		ReportsService:   reportsService,
		WorkspaceService: workspaceService,
		ReceiptURLs:      receiptURLs,
		AdminService:     adminService,
		AdminUser:        cfg.AdminUser,
		AdminPassword:    cfg.AdminPassword,
		WhatsAppAdmin:    whatsappAdmin,
		WhatsAppWebhook:  whatsappWebhook,
	})

	errCh := make(chan error, 1)
	go func() {
		slog.Info("listening", "port", cfg.Port, "env", cfg.Env)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- fmt.Errorf("serve: %w", err)
		}
	}()

	select {
	case <-ctx.Done():
		slog.Info("shutdown signal received")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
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
