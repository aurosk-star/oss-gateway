package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	generated "oneimg/ent"
	authadapter "oneimg/internal/adapter/auth"
	cryptoadapter "oneimg/internal/adapter/crypto"
	identityadapter "oneimg/internal/adapter/identity"
	"oneimg/internal/adapter/media"
	storageadapter "oneimg/internal/adapter/storage"
	controller "oneimg/internal/controller/http"
	s3protocol "oneimg/internal/controller/s3"
	"oneimg/internal/platform/config"
	"oneimg/internal/platform/postgres"
	"oneimg/internal/platform/telemetry"
	entrepository "oneimg/internal/repository/ent"
	"oneimg/internal/service"
)

type App struct {
	handler             http.Handler
	s3Handler           http.Handler
	entClient           *generated.Client
	objects             *media.LocalStore
	storage             *storageadapter.Registry
	cancelRecovery      context.CancelFunc
	recoveryDone        chan struct{}
	cancelReplica       context.CancelFunc
	replicaDone         chan struct{}
	cancelDirect        context.CancelFunc
	directDone          chan struct{}
	cancelStorageHealth context.CancelFunc
	storageHealthDone   chan struct{}
}

func New(ctx context.Context, cfg config.Config) (*App, error) {
	imageFetcher, err := media.NewImageFetcher(cfg.ImageImportDNSTLS)
	if err != nil {
		return nil, err
	}
	storageOutbound, err := storageadapter.NewOutboundPolicy(cfg.StoragePrivateEndpoints, cfg.ImageImportDNSTLS)
	if err != nil {
		return nil, err
	}
	connectContext, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	database, err := postgres.Open(connectContext, cfg)
	if err != nil {
		return nil, err
	}
	entClient := postgres.NewEntClient(database)
	if err := postgres.Migrate(connectContext, database); err != nil {
		_ = entClient.Close()
		return nil, err
	}
	if err := entrepository.EnsureLocalBucket(connectContext, entClient); err != nil {
		_ = entClient.Close()
		return nil, err
	}
	healthRepository := entrepository.NewHealthRepository(database)
	healthService := service.NewHealthService(healthRepository)
	healthController := controller.NewHealthController(healthService)
	seoSettingsRepository := entrepository.NewSEOSettingsRepository(entClient)
	seoController := controller.NewSEOSettingsController(service.NewSEOSettingsService(seoSettingsRepository))
	userRepository := entrepository.NewUserRepository(entClient)
	sessionRepository := entrepository.NewSessionRepository(entClient)
	authSettingsRepository := entrepository.NewAuthSettingsRepository(entClient)
	passwordHasher := authadapter.BcryptHasher{}
	authService := service.NewAuthService(userRepository, sessionRepository, authSettingsRepository, passwordHasher, authadapter.RandomTokenSource{}, cfg.SessionTTL, time.Now)
	if err := authService.EnsureDefaultAdmin(connectContext, cfg.DefaultAdminUsername, cfg.DefaultAdminPassword); err != nil {
		_ = entClient.Close()
		return nil, err
	}
	cipher := cryptoadapter.NewAESGCMCipher(cfg.ConfigSecret)
	loginHistory := service.NewLoginHistory(entrepository.NewLoginHistoryRepository(entClient))
	authService = loginHistory.TrackPassword(authService)
	signer := authadapter.HMACFlowSigner{Key: []byte(cfg.ConfigSecret)}
	tokenSource := authadapter.RandomExternalTokenSource{}
	limiter := authadapter.NewMemoryExternalAuthRateLimiter()
	oidcProvider := identityadapter.NewOIDCProvider()
	casProvider := identityadapter.NewCASProvider()
	flowRepository := entrepository.NewExternalAuthFlowRepository(entClient)
	identityRepository := entrepository.NewExternalIdentityRepository(entClient)
	unitOfWork := entrepository.NewUnitOfWork(entClient)
	externalAuthService := loginHistory.TrackExternal(service.NewExternalAuthService(service.ExternalAuthServiceDeps{
		AuthSettingsRepository:     authSettingsRepository,
		ExternalAuthFlowRepository: flowRepository,
		ExternalIdentityRepository: identityRepository,
		UnitOfWork:                 unitOfWork,
		OIDCProvider:               oidcProvider,
		CASProvider:                casProvider,
		SecretCipher:               cipher,
		ExternalTokenSource:        tokenSource,
		FlowCookieSigner:           signer,
		ExternalAuthRateLimiter:    limiter,
		SessionTokenSource:         authadapter.RandomTokenSource{},
		PasswordHasher:             passwordHasher,
		SessionTTL:                 cfg.SessionTTL,
		AppURL:                     cfg.AppURL,
		Now:                        time.Now,
	}))
	guestAuthService := service.NewGuestAuthService(entrepository.NewGuestIdentityRepository(entClient), sessionRepository, authSettingsRepository, authadapter.RandomTokenSource{}, cfg.SessionTTL, time.Now)
	credentialRepository := entrepository.NewAPICredentialRepository(entClient)
	credentials := service.NewAPICredentialService(credentialRepository, userRepository, authSettingsRepository, time.Now)
	verification := service.NewHumanVerification(authadapter.NewCapPow(), authadapter.NewTurnstileVerifier(), cipher)
	authController := controller.NewAuthControllerWithExternalAuth(authService, externalAuthService, cfg.SessionTTL, cfg.CookieSecure()).WithGuestAuth(guestAuthService).WithAPICredentials(credentials).WithHumanVerification(verification)
	accountSessionService := service.NewSessionManagementService(entrepository.NewAccountSessionRepository(entClient), authadapter.RandomTokenSource{}, time.Now, cfg.SessionTTL)
	accountSessionController := controller.NewAccountSessionController(authService, accountSessionService, cfg.CookieSecure()).WithLifecycle(service.NewAccountLifecycleService(entrepository.NewAccountLifecycleRepository(entClient), userRepository, passwordHasher, authadapter.RandomTokenSource{}, cfg.SessionTTL, time.Now), authController)
	externalAuthController := controller.NewExternalAuthController(externalAuthService, cfg.SessionTTL, cfg.CookieSecure())
	storageRepository := entrepository.NewStorageBucketRepository(entClient)
	userService := service.NewUserManagementService(userRepository, authSettingsRepository, passwordHasher, authadapter.RandomSecretSource{}, storageRepository)
	userController := controller.NewUserController(userService)
	router := gin.New()
	metrics := telemetry.New(database, cfg.MetricsToken)
	if cfg.MetricsToken != "" {
		router.GET("/metrics", gin.WrapH(metrics))
	}
	router.Use(controller.RequestID(), gin.LoggerWithConfig(gin.LoggerConfig{
		SkipPaths: []string{"/api/auth/oidc/callback", "/api/auth/cas/callback"},
		Formatter: controller.FormatRequestLog,
	}), gin.CustomRecoveryWithWriter(nil, controller.RecoverRequest))
	if err := controller.ConfigureDeployment(router, cfg); err != nil {
		_ = entClient.Close()
		return nil, err
	}
	healthController.Register(router)
	api := router.Group("/api")
	api.Use(controller.CaptureSessionEpoch(sessionRepository))
	seoController.Register(api)
	authController.Register(api)
	controller.NewAPICredentialController(authService, credentials).Register(api)
	accountSessionController.Register(api)
	externalAuthController.Register(api)
	controller.RegisterLoginHistory(api, authService, loginHistory)
	controller.RegisterSettings(api, authService, service.NewSettingsService(authSettingsRepository, seoSettingsRepository, cipher, cfg.AppURL, credentialRepository, verification))
	userController.Register(api.Group("", controller.RequireAuth(authService, false)))
	storageRoot := cfg.LocalStorageRoot
	if storageRoot == "" {
		storageRoot = "uploads"
	}
	objects, err := media.NewLocalStore(storageRoot, cfg.ConfigSecret)
	if err != nil {
		_ = entClient.Close()
		return nil, fmt.Errorf("open local storage: %w", err)
	}
	storageRegistry := storageadapter.NewRegistry(entClient, cipher.Decrypt, storageRoot, cfg.ConfigSecret, storageOutbound)
	privateFiles := service.NewPrivateFiles(entrepository.NewPrivateFiles(entClient), authSettingsRepository, objects, storageRegistry, authadapter.RandomTokenSource{}, time.Now)
	controller.NewPrivateFileController(privateFiles).Register(api, controller.RequireAuth(authService, false))
	s3Objects := service.NewS3Objects(entrepository.NewS3Objects(entClient), privateFiles)
	s3Credentials := service.NewS3Credentials(entrepository.NewS3Credentials(entClient), cryptoadapter.NewAESGCMCipher(cfg.ConfigSecret+"\x00s3-credentials"), time.Now)
	s3Enabled := cfg.S3ListenAddr != "" && !cfg.DemoMode
	controller.RegisterS3Management(api, controller.RequireAuth(authService, false), s3Objects, s3Credentials, s3Enabled)
	multipart := newS3MultipartBackend(entrepository.NewS3Multipart(entClient), objects, s3Objects, time.Now)
	var s3Handler http.Handler
	if s3Enabled {
		s3Handler = s3protocol.NewHandler(&s3Backend{objects: s3Objects, credentials: s3Credentials, s3MultipartBackend: multipart}, "us-east-1", 0)
	}
	replicaWorker := service.NewReplicaWorker(
		entrepository.NewReplicaTasks(entClient),
		entrepository.NewReplicaSource(entClient),
		storageRegistry,
		time.Now,
	)
	localImages := service.NewLocalImages(entrepository.NewLocalImages(entClient), authSettingsRepository, objects, time.Now).
		WithDelivery(entrepository.NewImageDelivery(entClient), storageRegistry)
	localImageController := controller.NewLocalImageController(localImages, cfg.AppURL, imageFetcher).WithAppOrigins(cfg.TrustedAppOrigins()...)
	localImageController.Register(router, api, authController.RequireImageScope)
	operations := service.NewOperationsService(entrepository.NewOperationsRepository(entClient, database), authSettingsRepository, time.Now)
	controller.NewOperationsController(operations, localImageController, cfg.AppURL).Register(api, authController.RequireImageScope(""))
	controller.NewGalleryController(service.NewGalleryService(entrepository.NewGalleryRepository(entClient), authSettingsRepository, localImages.Delete)).Register(api, authController.RequireImageScope)
	directTasks := entrepository.NewDirectUploadTasks(entClient)
	directStorage := directStorageProvider{registry: storageRegistry}
	directUploads := service.NewDirectUploadService(directTasks, directStorage, time.Now)
	controller.NewDirectUploadController(directUploads).Register(api, authController.RequireImageScope(service.DirectUploadScope))
	directWorker := service.NewDirectUploadWorker(directTasks, directStorage, time.Now).WithEncryption(objects.EncodeStored)
	probeFactory := storageProbeFactory{localRoot: storageRoot, secret: cfg.ConfigSecret, outbound: storageOutbound}
	storageService := service.NewStorageManagementService(storageRepository, cipher, probeFactory, authSettingsRepository)
	storageRoutes := api.Group("", controller.RequireAuth(authService, false))
	controller.NewStorageBucketController(storageService).Register(storageRoutes)
	storageHealth := service.NewStorageHealth(storageRepository, entrepository.NewStorageHealth(entClient), cipher, probeFactory, time.Now)
	controller.RegisterStorageHealth(storageRoutes, storageHealth)
	storageHealthContext, cancelStorageHealth := context.WithCancel(ctx)
	storageHealthDone := make(chan struct{})
	go func() {
		defer close(storageHealthDone)
		storageHealth.Run(storageHealthContext)
	}()
	recoveryContext, cancelRecovery := context.WithCancel(ctx)
	recoveryDone := make(chan struct{})
	go recoverUploads(recoveryContext, localImages, privateFiles, multipart, metrics, recoveryDone)
	replicaContext, cancelReplica := context.WithCancel(ctx)
	replicaDone := make(chan struct{})
	go runReplicaWorker(replicaContext, entClient, replicaWorker, metrics, replicaDone)
	directContext, cancelDirect := context.WithCancel(ctx)
	directDone := make(chan struct{})
	go runDirectUploadRecovery(directContext, directUploads, directWorker, metrics, directDone)
	return &App{handler: metrics.HTTP("api", router), s3Handler: metrics.HTTP("s3", s3Handler), entClient: entClient, objects: objects, storage: storageRegistry, cancelRecovery: cancelRecovery, recoveryDone: recoveryDone, cancelReplica: cancelReplica, replicaDone: replicaDone, cancelDirect: cancelDirect, directDone: directDone, cancelStorageHealth: cancelStorageHealth, storageHealthDone: storageHealthDone}, nil
}

func (a *App) Handler() http.Handler { return a.handler }

func (a *App) S3Handler() http.Handler { return a.s3Handler }

func recoverUploads(ctx context.Context, images *service.LocalImages, files *service.PrivateFiles, multipart *s3MultipartBackend, metrics *telemetry.Metrics, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		recoveryContext, cancel := context.WithTimeout(ctx, 30*time.Second)
		started := time.Now()
		err := images.RecoverExpiredUploads(recoveryContext)
		metrics.ObserveWorker("local_upload_cleanup", started, err)
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.Warn("recover expired local uploads", "error", err)
		}
		multipartContext, cancelMultipart := context.WithTimeout(ctx, 30*time.Second)
		started = time.Now()
		err = multipart.Sweep(multipartContext)
		metrics.ObserveWorker("multipart_cleanup", started, err)
		cancelMultipart()
		if err != nil && ctx.Err() == nil {
			slog.Warn("recover expired S3 multipart uploads", "error", err)
		}
		recoveryContext, cancel = context.WithTimeout(ctx, 30*time.Second)
		started = time.Now()
		err = files.Sweep(recoveryContext)
		metrics.ObserveWorker("private_file_cleanup", started, err)
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.Warn("recover private files and shares", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func runReplicaWorker(ctx context.Context, client *generated.Client, worker *service.ReplicaWorker, metrics *telemetry.Metrics, done chan struct{}) {
	defer close(done)
	var nextReconcile time.Time
	for ctx.Err() == nil {
		if !time.Now().Before(nextReconcile) {
			reconcileCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := entrepository.ReconcileStorageAccounting(reconcileCtx, client)
			cancel()
			nextReconcile = time.Now().Add(10 * time.Minute)
			if err != nil && ctx.Err() == nil {
				slog.Warn("reconcile storage accounting", "error", err)
			}
		}
		started := time.Now()
		err := worker.RunOnce(ctx)
		metrics.ObserveWorker("replica_poll", started, err)
		if err != nil && ctx.Err() == nil {
			slog.Warn("replica worker stopped for retry", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func runDirectUploadRecovery(ctx context.Context, uploads *service.DirectUploadService, worker *service.DirectUploadWorker, metrics *telemetry.Metrics, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var lastSweep time.Time
	for {
		if time.Since(lastSweep) >= time.Minute {
			lastSweep = time.Now()
			sweepCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			_, err := uploads.SweepExpired(sweepCtx)
			cancel()
			if err != nil && ctx.Err() == nil {
				slog.Warn("recover expired direct uploads", "error", err)
			}
		}
		started := time.Now()
		err := worker.RunOnce(ctx)
		metrics.ObserveWorker("direct_upload_poll", started, err)
		if err != nil && ctx.Err() == nil {
			slog.Warn("process direct upload", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (a *App) Close() error {
	a.cancelRecovery()
	a.cancelReplica()
	a.cancelDirect()
	a.cancelStorageHealth()
	<-a.recoveryDone
	<-a.replicaDone
	<-a.directDone
	<-a.storageHealthDone
	return errors.Join(a.entClient.Close(), a.objects.Close(), a.storage.Close())
}
