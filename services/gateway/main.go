// Gateway — entry point, routing, and core interaction dispatch.
//
// Responsibilities:
//   - Accept POST /v1/interactions with a JSON body
//   - Authenticate caller via JWT (see auth.go)
//   - Resolve agent + ACL by calling the registry service
//   - Route to the correct engagement-level handler
//   - Emit a tagged event to the Postgres outbox (NFR3)
//   - Return the result to the caller
//
// Handler files:
//   - handlers_questions.go    question submission, inbox, answer flow
//   - handlers_notifications.go notifications read/mark-seen
//   - handlers_demand.go       demand signals, gap report, suggestions
//   - agent_invoke.go          invokeAgent, probeAgent, validEngagementLevel
//   - review_wrapper.go        review thread handlers (internal/review)
//   - consultancy_wrapper.go   consultancy engagement handlers (internal/consultancy)
//   - forums.go                discussion forum handlers
//   - approval.go              interaction approval gate (FR31)
//   - dispatch.go              access level, approval and runtime rules for every run
package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/eyelock/collective/adapters/channels"
	"github.com/eyelock/collective/domain/discussion"
	"github.com/eyelock/collective/domain/task"
	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/libs/env"
	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/libs/outbound"
	"github.com/eyelock/collective/libs/skills"
	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/bindings"
	"github.com/eyelock/collective/services/gateway/internal/collective"
	"github.com/eyelock/collective/services/gateway/internal/consultancy"
	"github.com/eyelock/collective/services/gateway/internal/containers"
	"github.com/eyelock/collective/services/gateway/internal/dataexport"
	"github.com/eyelock/collective/services/gateway/internal/demand"
	"github.com/eyelock/collective/services/gateway/internal/echo"
	"github.com/eyelock/collective/services/gateway/internal/forums"
	"github.com/eyelock/collective/services/gateway/internal/identityproof"
	"github.com/eyelock/collective/services/gateway/internal/inbound"
	"github.com/eyelock/collective/services/gateway/internal/integrations"
	"github.com/eyelock/collective/services/gateway/internal/interactions"
	"github.com/eyelock/collective/services/gateway/internal/memberoffboard"
	"github.com/eyelock/collective/services/gateway/internal/notifications"
	"github.com/eyelock/collective/services/gateway/internal/outbox"
	"github.com/eyelock/collective/services/gateway/internal/outboxemit"
	"github.com/eyelock/collective/services/gateway/internal/partyclient"
	"github.com/eyelock/collective/services/gateway/internal/pending"
	"github.com/eyelock/collective/services/gateway/internal/perms"
	"github.com/eyelock/collective/services/gateway/internal/platformmodeladmin"
	"github.com/eyelock/collective/services/gateway/internal/projectsuggest"
	"github.com/eyelock/collective/services/gateway/internal/questions"
	"github.com/eyelock/collective/services/gateway/internal/recognition"
	"github.com/eyelock/collective/services/gateway/internal/review"
	"github.com/eyelock/collective/services/gateway/internal/safeguards"
	"github.com/eyelock/collective/services/gateway/internal/schedule"
	"github.com/eyelock/collective/services/gateway/internal/slackmirror"
	"github.com/eyelock/collective/services/gateway/internal/spinewriters"
	"github.com/eyelock/collective/services/gateway/internal/tickets"
	"github.com/eyelock/collective/services/gateway/internal/transitions"
	"github.com/eyelock/collective/services/gateway/internal/usage"
	"github.com/eyelock/collective/services/gateway/internal/visibility"
	"github.com/eyelock/collective/services/gateway/internal/webhooks"
	"github.com/eyelock/collective/services/gateway/internal/workspacekey"
)

// main starts the gateway service.
//
//	@title           Collective Gateway API
//	@version         1.0
//	@description     Single entry point for all agent interactions, engagement flows, and collaboration primitives.
//	@description     Every request requires a JWT bearer token in the Authorization header (issued by Keycloak).
//	@host            localhost:7100
//	@BasePath        /
//
//	@securityDefinitions.apikey  BearerAuth
//	@in                          header
//	@name                        Authorization
//	@description                 JWT bearer token. Format: "Bearer <token>"
func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	port := getenv("GATEWAY_PORT", "7100")
	dbURL := getenv("DATABASE_URL", "postgres://collective:dev@localhost:5432/collective?sslmode=disable")
	issuers := parseIssuerURLs()
	audience := getenv("OIDC_AUDIENCE", "collective-platform")
	registryURL := getenv("REGISTRY_URL", "http://localhost:7101")
	// Peer URLs the gateway didn't previously need for its own dispatch but
	// does need to fan out GET /v1/status checks (ADR-0174) — same
	// getenv(NAME, "http://localhost:<port>") convention as registryURL above
	// (ADR-0155), zero-config in dev.
	meterURL := getenv("METER_URL", "http://localhost:7300")
	notifierURL := getenv("NOTIFIER_URL", "http://localhost:7400")
	conciergeURL := getenv("CONCIERGE_URL", "http://localhost:7200")
	collectiveMCPURL := getenv("COLLECTIVE_MCP_URL", "http://localhost:7201")
	webURL := getenv("WEB_URL", "http://localhost:7500")
	anthropicKey := os.Getenv("ANTHROPIC_API_KEY")
	anthropicModel := getenv("ANTHROPIC_MODEL", defaultModel)

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		logger.Error("postgres connect failed", "err", err)
		os.Exit(1)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		logger.Error("postgres ping failed", "err", err)
		os.Exit(1)
	}

	authn, err := NewAuthenticator(ctx, issuers, audience, auth.SQLMemberLookup(pool.QueryRow), logger)
	if err != nil {
		logger.Error("authenticator init failed", "err", err, "issuers", issuers)
		os.Exit(1)
	}
	logger.Info("authenticator ready", "issuers", issuers, "audience", audience)

	publicURL := getenv("GATEWAY_PUBLIC_URL", "http://localhost:"+port)
	pem := getenv("COLLECTIVE_SIGNING_KEY_PEM", "")
	if pem == "" {
		logger.Error("COLLECTIVE_SIGNING_KEY_PEM is required — run 'make dev-keys' to generate a dev key (ADR-0071)")
		os.Exit(1)
	}
	signer, err := auth.NewSignerFromPEM(publicURL, []byte(pem))
	if err != nil {
		logger.Error("collective signer init failed", "err", err)
		os.Exit(1)
	}
	logger.Info("collective signer ready", "issuer", publicURL)

	authn.EnableMemberTokens(signer.PublicJWKS(), signer.Issuer())

	registry := &registryClient{
		baseURL: registryURL,
		signer:  signer,
		http:    &http.Client{Timeout: 2 * time.Second},
	}
	logger.Info("registry client ready", "url", registryURL)

	// Keycloak provisioner (ADR-0120): creates the invited member's real login at
	// accept. Realm-scoped manage-users service account; the secret is shared
	// across an installation's realms. Absent secret → accept fails honestly.
	keycloakURL := getenv("KEYCLOAK_URL", "http://localhost:8080")
	kc := newKCClient(
		keycloakURL,
		getenv("COLLECTIVE_PROVISIONER_CLIENT_ID", "collective-provisioner"),
		os.Getenv("COLLECTIVE_PROVISIONER_SECRET"),
	)
	logger.Info("keycloak provisioner ready", "configured", kc.Configured())

	llm := NewLLMClient(anthropicKey, anthropicModel)
	llm.Logger = logger // sustained platform-key failure alerting (#374)
	// The operator's own OpenAI-compatible server (ADR-0119 amendment). The
	// key is read only with the address: on its own, OPENAI_API_KEY stays the
	// concierge's and the gateway spends nothing on it.
	if base := os.Getenv("OPENAI_API_BASE"); base != "" {
		if err := llm.useOpenAIServer(base, os.Getenv("OPENAI_API_KEY")); err != nil {
			logger.Error("OPENAI_API_BASE is not usable", "err", err)
			os.Exit(1)
		}
		logger.Info("openai vendor served by the operator's model server", "address", llm.openAIServer)
	}
	logger.Info("llm client ready", "available", llm.Available(), "model", anthropicModel)

	collectives, err := collective.NewCache(ctx, pool)
	if err != nil {
		logger.Error("collective cache init failed", "err", err)
		os.Exit(1)
	}
	registry.collectives = collectives
	logger.Info("collective cache ready")

	rootKey := workspacekey.LoadRootKeyOrEphemeral(logger)
	keyStore := &workspacekey.PgxKeyStore{Pool: pool, RootKey: rootKey}

	// dataExportDeps is constructed before the River workers below since
	// Worker/CleanupWorker hold a pointer to it — Jobs is set once riverClient
	// exists (same mutate-after-construction shape the old srv.exportJobs
	// assignment used), since RunDataExport only needs Store, not Jobs.
	dataExportDeps := &dataexport.Deps{
		Store:       dataexport.PgxStore{Pool: pool},
		Collectives: collectives,
		Logger:      logger,
	}

	// Live-event substrate (ADR-0141): one dedicated LISTEN connection feeds the
	// in-process hub the SSE handlers subscribe to. Off-pool standalone conn so it
	// never starves the request pool. Background context — runs for the process.
	eventHub := forums.NewEventHub()
	go forums.ListenEvents(context.Background(), dbURL, eventHub, logger)

	deliveryRegistry := newDeliveryRegistry()

	evalFixtures := newDiskAgentEvalFixtures()
	srv := &server{
		logger:              logger,
		db:                  pool,
		registry:            registry,
		agentEditors:        registry,
		evalsTokens:         registry,
		perms:               registry,
		skillRuntime:        pgxSkillRuntimeStore{pool: pool},
		keyStore:            keyStore,
		nativeCap:           registry,
		skillRouting:        pgxSkillRoutingStore{pool: pool},
		routingEstimator:    pgxRoutingEstimatorStore{pool: pool},
		routingCandidates:   pgxRoutingCandidateStore{pool: pool},
		skillEvals:          pgxSkillEvalStore{pool: pool},
		evalLoader:          pgxEvalSkillLoader{pool: pool, keyStore: keyStore, logger: logger},
		silver:              pgxSilverStore{pool: pool, keyStore: keyStore},
		evalSettings:        pgxSilverStore{pool: pool, keyStore: keyStore},
		evalCosts:           pgxEvalCostStore{pool: pool},
		gold:                pgxGoldStore{pool: pool},
		securityScans:       pgxSecurityScanStore{pool: pool},
		shadowCandidates:    pgxShadowCandidateLoader{pool: pool, keyStore: keyStore, logger: logger},
		shadowDispatch:      pgxShadowDispatchStore{pool: pool, keyStore: keyStore},
		securityScanner:     newSkillspectorAdapter(getenv("SECURITY_SCANNER_URL", ""), signer),
		invites:             registry,
		llm:                 llm,
		collectives:         collectives,
		notifications:       notifications.PgxStore{Pool: pool},
		questions:           questions.PgxStore{Pool: pool},
		outbox:              outbox.PgxStore{Pool: pool},
		reviews:             review.PgxStore{Pool: pool},
		consultancy:         consultancy.PgxStore{Pool: pool},
		pending:             pending.PgxStore{Pool: pool},
		confirmations:       pgxConfirmationStore{pool: pool},
		forums:              forums.PgxStore{Pool: pool},
		events:              eventHub,
		discussion:          &forums.Adapter{Store: forums.PgxStore{Pool: pool}},
		slack:               slackmirror.NewPoster(getenv("SLACK_API_BASE", ""), getenv("SLACK_BOT_TOKEN", "")),
		tickets:             tickets.PgxStore{Pool: pool},
		task:                &tickets.DiscussionAdapter{Store: tickets.PgxStore{Pool: pool}},
		schedule:            schedule.PgxStore{Pool: pool},
		partnerIntegrations: integrations.PgxStore{Pool: pool, KeyStore: keyStore},
		llmDispatch:         pgxLLMDispatchStore{pool: pool, keyStore: keyStore},
		platformAdmins:      platformmodeladmin.PgxStore{Pool: pool},
		platformAudit:       platformmodeladmin.PgxStore{Pool: pool},
		bindings:            bindings.PgxStore{Pool: pool},
		inboundResolver:     inbound.PgxResolver{Pool: pool},
		commentProofs:       identityproof.PgxStore{Pool: pool},
		echos:               echo.PgxStore{Pool: pool},
		webhookDedup:        webhooks.PgxStore{Pool: pool},
		transitions:         transitions.PgxStore{Pool: pool},
		interactions:        interactions.PgxStore{Pool: pool},
		signer:              signer,
		kc:                  kc,
		runtime:             newPartnerRuntimeClient(signer, 0),
		parties:             &partyclient.Client{BaseURL: registryURL, Signer: signer, HTTP: &http.Client{Timeout: 2 * time.Second}},
		visibility:          &visibility.Client{BaseURL: registryURL, Signer: signer, HTTP: &http.Client{Timeout: 2 * time.Second}},
		conciergeSettings:   &conciergeSettingsClient{baseURL: registryURL, http: &http.Client{Timeout: 2 * time.Second}},
		delivery:            deliveryRegistry,
		authn:               authn,
		registryURL:         registryURL,
		meterURL:            meterURL,
		notifierURL:         notifierURL,
		conciergeURL:        conciergeURL,
		collectiveMCPURL:    collectiveMCPURL,
		webURL:              webURL,
		keycloakURL:         keycloakURL,
		dbPing:              pool.Ping,
		agentEvals:          pgxAgentEvalStore{pool: pool},
		evalSuites:          pgxEvalSuiteStore{pool: pool},
		agentEvalFixtures:   evalFixtures,
	}
	if err := evalFixtures.RootErr(); err != nil {
		// Not fatal: stored suites run without them.
		logger.Warn("agent eval starting points unavailable", "err", err)
	}

	// Raw inbound-event archive (replay/backfill insurance) — on by default,
	// INBOUND_EVENT_LOG=false opts out.
	if getenv("INBOUND_EVENT_LOG", "true") == "true" {
		srv.inboundLog = inbound.PgxEventLog{Pool: pool}
	}
	srv.releaseAnnounceToken = getenv("RELEASE_ANNOUNCE_TOKEN", "")
	srv.goldSweepToken = getenv("GOLD_SWEEP_TOKEN", "")
	srv.shadowScanDispatchToken = getenv("SHADOW_SCAN_DISPATCH_TOKEN", "")
	srv.channel = getenv("COLLECTIVE_CHANNEL", "")
	srv.routingCandidateSweepToken = getenv("ROUTING_CANDIDATE_SWEEP_TOKEN", "")

	// River job runner (ADR-0140 §5) — Postgres-native, rides the same pgxpool.
	// Runs inside the gateway: the one service that owns LLM dispatch, skill
	// loading, and billing, which a Silver run composes. The river_jobs schema is
	// applied by `migrate up` (a dedicated step), so the client only Start()s here.
	riverWorkers := river.NewWorkers()
	river.AddWorker(riverWorkers, &SilverEvalWorker{srv: srv})
	river.AddWorker(riverWorkers, &SecurityScanWorker{srv: srv})
	river.AddWorker(riverWorkers, &ShadowScanDispatchWorker{srv: srv})
	river.AddWorker(riverWorkers, &GoldSweepWorker{srv: srv})
	river.AddWorker(riverWorkers, &dataexport.Worker{Deps: dataExportDeps})
	river.AddWorker(riverWorkers, &dataexport.CleanupWorker{Deps: dataExportDeps})
	river.AddWorker(riverWorkers, &RoutingCandidateWorker{srv: srv})
	river.AddWorker(riverWorkers, &AgentEvalWorker{srv: srv})
	river.AddWorker(riverWorkers, &ApprovalSweepWorker{srv: srv})
	riverClient, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Queues:  map[string]river.QueueConfig{river.QueueDefault: {MaxWorkers: 4}},
		Workers: riverWorkers,
		Logger:  logger,
		// Reaper for agent_evals rows stuck 'running' after River exhausts
		// retries on a permanently-failing job (ADR-0177) — a no-op for every
		// other job kind (Silver/Security/Gold unaffected).
		ErrorHandler: agentEvalErrorHandler{srv: srv},
		// Gold's recurring cadence (ADR-0149, S7) — the seam wired empty since
		// S3 so the scheduler never had to be retrofitted. GOLD_SWEEP_INTERVAL_SECONDS
		// overrides the 1-hour default (mirrors DEMAND_RETENTION_SWEEP_SECONDS/
		// FORUM_RETENTION_SWEEP_SECONDS — e2e sets it low so a real sweep tick
		// is observable within a test's lifetime, no synchronous bypass needed).
		PeriodicJobs: []*river.PeriodicJob{
			river.NewPeriodicJob(
				river.PeriodicInterval(goldSweepInterval()),
				func() (river.JobArgs, *river.InsertOpts) { return GoldSweepArgs{}, nil },
				&river.PeriodicJobOpts{RunOnStart: false},
			),
			// Data export archive expiry sweep (#326) — same cadence pattern,
			// its own env override (DATA_EXPORT_CLEANUP_INTERVAL_SECONDS).
			river.NewPeriodicJob(
				river.PeriodicInterval(dataexport.CleanupInterval()),
				func() (river.JobArgs, *river.InsertOpts) { return dataexport.CleanupArgs{}, nil },
				&river.PeriodicJobOpts{RunOnStart: false},
			),
			// Shadow scan dispatch (ADR-0181 §Slice 3) — finds import candidates
			// registry staged and scans them; own cadence, short by default (a
			// cheap local-DB query), SHADOW_SCAN_DISPATCH_INTERVAL_SECONDS override.
			river.NewPeriodicJob(
				river.PeriodicInterval(shadowScanDispatchInterval()),
				func() (river.JobArgs, *river.InsertOpts) { return ShadowScanDispatchArgs{}, nil },
				&river.PeriodicJobOpts{RunOnStart: false},
			),
			// ADR-0159 §3-§5 (issue #503) — the hot-skill detection + staleness
			// re-check tick. ROUTING_CANDIDATE_INTERVAL_SECONDS overrides the
			// 1-hour default, same e2e pattern as Gold's sweep.
			river.NewPeriodicJob(
				river.PeriodicInterval(routingCandidateInterval()),
				func() (river.JobArgs, *river.InsertOpts) { return RoutingCandidateArgs{}, nil },
				&river.PeriodicJobOpts{RunOnStart: false},
			),
			// Closes approved runs a restart cut short (ADR-0197). Runs on
			// start, which is when such a run is most likely to be waiting.
			river.NewPeriodicJob(
				river.PeriodicInterval(approvalSweepInterval),
				func() (river.JobArgs, *river.InsertOpts) { return ApprovalSweepArgs{}, nil },
				&river.PeriodicJobOpts{RunOnStart: true},
			),
		},
	})
	if err != nil {
		logger.Error("river client init failed", "err", err)
		os.Exit(1)
	}
	srv.evalJobs = riverEnqueuer{client: riverClient}
	srv.securityJobs = riverSecurityEnqueuer{client: riverClient}
	dataExportDeps.Jobs = dataexport.RiverEnqueuer{Client: riverClient}
	srv.agentEvalJobs = riverEnqueuer{client: riverClient}
	if err := riverClient.Start(ctx); err != nil {
		logger.Error("river client start failed", "err", err)
		os.Exit(1)
	}
	defer func() { _ = riverClient.Stop(context.Background()) }()
	logger.Info("river job runner ready")

	// Handler-bearing domains extracted under ADR-0176's Deps-struct pattern
	// own their own dependency structs, constructed here rather than carried
	// as *server fields.
	projectSuggestDeps := &projectsuggest.Deps{
		Store:       projectsuggest.PgxStore{Pool: pool},
		Collectives: collectives,
		Logger:      logger,
	}
	memberOffboardDeps := &memberoffboard.Deps{
		KC:          kc,
		Offboarder:  registry,
		Perms:       registry,
		Collectives: collectives,
		Logger:      logger,
	}
	interactionsDeps := &interactions.Deps{
		Store:       srv.interactions,
		Parties:     srv.parties,
		Collectives: collectives,
		Logger:      logger,
	}
	usageDeps := &usage.Deps{
		Gatherer:    dataExportDeps.Store,
		Outbox:      outbox.PgxStore{Pool: pool},
		Collectives: collectives,
		Logger:      logger,
	}
	demandDeps := &demand.Deps{
		Store:       demand.PgxStore{Pool: pool},
		Outbox:      outbox.PgxStore{Pool: pool},
		Collectives: collectives,
		Logger:      logger,
	}
	questionsDeps := &questions.Deps{
		Store:       srv.questions,
		Collectives: collectives,
		Logger:      logger,
	}
	srv.questionsDeps = questionsDeps
	notificationsDeps := &notifications.Deps{
		Store:       srv.notifications,
		Forums:      srv.forums,
		Collectives: collectives,
		Logger:      logger,
	}
	scheduleDeps := &schedule.Deps{
		Store:               srv.schedule,
		Collectives:         collectives,
		Logger:              logger,
		Perms:               srv.perms,
		Notifications:       srv.notifications,
		Parties:             srv.parties,
		PartnerIntegrations: schedulePartnerIntegrationsAdapter{store: srv.partnerIntegrations},
		// The feed route (/schedule/feed/{token}.ics) lives on THIS server's own
		// mux, not web's — it must resolve on the gateway's own public origin
		// (GATEWAY_PUBLIC_URL), not web's. Using WEB_PUBLIC_URL here 404'd every
		// feed link whenever gateway and web sit behind different origins (any
		// split-port local dev setup), found during the S6 walkthrough.
		FeedHost:   schedule.ScheduleFeedHostFrom(publicURL),
		FeedScheme: schedule.ScheduleFeedSchemeFrom(publicURL),
	}
	srv.scheduleDeps = scheduleDeps
	recognitionDeps := &recognition.Deps{
		Questions:   srv.questions,
		Reviews:     recognitionReviewsAdapter{store: srv.reviews},
		DB:          pool,
		Collectives: collectives,
		Logger:      logger,
	}
	containersDeps := &containers.Deps{
		Integrations: containersIntegrationsAdapter{store: srv.partnerIntegrations},
		Collectives:  collectives,
		Logger:       logger,
	}
	integrationsDeps := srv.integrationsDeps()
	safeguardsDeps := &safeguards.Deps{
		Registry: safeguardsRegistryAdapter{resolver: srv.registry},
		Logger:   logger,
	}
	transitionsDeps := &transitions.Deps{
		Store:       srv.transitions,
		Parties:     srv.parties,
		Collectives: collectives,
		Logger:      logger,
	}
	forumsDeps := &forums.Deps{
		Store:                srv.forums,
		Collectives:          collectives,
		Logger:               logger,
		DB:                   pool,
		Discussion:           srv.discussion,
		Slack:                srv.slack,
		SlackHandleLookup:    srv.slackHandleLookup,
		Bindings:             forumsBindingsAdapter{srv: srv},
		Registry:             forumsRegistryAdapter{resolver: srv.registry},
		LLM:                  forumsAgentInvoker{srv: srv},
		Skills:               forumsSkillsAdapter{srv: srv},
		ExternalAuthors:      forumsExternalAuthorsAdapter{srv: srv},
		Outbox:               &outboxemit.Emitter{Outbox: srv.outbox, Logger: logger, Counterfactual: srv.counterfactualEstimate},
		Events:               srv.events,
		Channel:              srv.channel,
		ReleaseAnnounceToken: srv.releaseAnnounceToken,
	}
	srv.forumsDeps = forumsDeps

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", srv.handleHealth)
	mux.HandleFunc("GET /v1/status", srv.handleStatus)
	mux.HandleFunc("GET /v1/.well-known/jwks.json", srv.handleJWKS)
	mux.HandleFunc("GET /v1/.well-known/collective-configuration", srv.handleCollectiveConfiguration)
	mux.HandleFunc("POST /v1/internal/dispatch", srv.handleInternalDispatch)
	mux.HandleFunc("POST /v1/internal/deliver", srv.handleInternalDeliver)
	mux.HandleFunc("POST /v1/internal/release-announce", forumsDeps.HandleReleaseAnnounce)
	mux.HandleFunc("POST /v1/internal/gold-sweep", srv.handleGoldSweepNow)
	mux.HandleFunc("POST /v1/internal/shadow-scan-dispatch", srv.handleShadowScanDispatchNow)
	// Public, token-gated (ADR-0162 §6, S3) — not under /v1/, no session auth;
	// calendar clients fetch this directly. The token itself is the credential.
	// {token} captures the whole final segment including ".ics" (net/http
	// ServeMux wildcards can't mix literal suffix into the same segment); the
	// handler strips the suffix itself.
	mux.HandleFunc("GET /schedule/feed/{token}", scheduleDeps.HandleScheduleFeed)
	mux.HandleFunc("POST /v1/internal/routing-candidate-sweep", srv.handleRoutingCandidateSweepNow)
	mux.HandleFunc("POST /v1/inbound/{adapter}/events", srv.webhooksDeps().HandleInboundWebhook)
	mux.HandleFunc("POST /v1/invitations/accept", srv.handleAcceptInvitation)
	// ADR-0142: member offboarding — admin-gated, KC + registry.
	mux.Handle("POST /v1/admin/members/{partner_id}/deactivate", authn.Middleware(http.HandlerFunc(memberOffboardDeps.HandleDeactivateMember)))
	mux.Handle("POST /v1/admin/members/{partner_id}/reactivate", authn.Middleware(http.HandlerFunc(memberOffboardDeps.HandleReactivateMember)))
	mux.Handle("DELETE /v1/admin/members/{partner_id}", authn.Middleware(http.HandlerFunc(memberOffboardDeps.HandlePurgeMember)))
	// Captured once so the agent-eval worker can drive the SAME wrapped handler
	// chain a real member's call takes (ADR-0177 §4) — real token verification,
	// real registry ACL round-trip — rather than a synthetic in-process bypass.
	interactHandler := authn.Middleware(http.HandlerFunc(srv.handleInteract))
	srv.interactHandler = interactHandler
	mux.Handle("POST /v1/interactions", interactHandler)
	// Capture-from-use (ADR-0158, S5) — draft skill content from a concierge
	// transcript. Collection-level (no {id}); metered like eval-suggest, saves
	// nothing (the web layer owns persistence + human review).
	mux.Handle("POST /v1/skills/draft-from-transcript", authn.Middleware(http.HandlerFunc(srv.handleDraftFromTranscript)))

	// Skill evals (ADR-0140 §9) — all eval-related surfaces under /evals. Bronze
	// moved here from POST /v1/skills/{id}/bronze (ADR-0156, non-breaking rename).
	mux.Handle("GET /v1/evals/settings", authn.Middleware(http.HandlerFunc(srv.handleGetEvalSettings)))
	mux.Handle("PUT /v1/evals/settings", authn.Middleware(http.HandlerFunc(srv.handlePutEvalSettings)))
	mux.Handle("GET /v1/evals/suites", authn.Middleware(http.HandlerFunc(srv.handleListEvalSuites)))
	mux.Handle("GET /v1/skills/{id}/evals/estimate", srv.evalRoute(authn.Middleware, srv.handleEvalEstimate))
	mux.Handle("GET /v1/skills/{id}/evals", authn.Middleware(http.HandlerFunc(srv.handleGetEvals)))
	mux.Handle("PUT /v1/skills/{id}/evals", authn.Middleware(http.HandlerFunc(srv.handlePutEvals)))
	mux.Handle("POST /v1/skills/{id}/evals/suggest", authn.Middleware(http.HandlerFunc(srv.handleSuggestEvals)))
	mux.Handle("POST /v1/skills/{id}/evals/runs", srv.evalRoute(authn.Middleware, srv.handleEvalRunSubmit))
	mux.Handle("GET /v1/skills/{id}/evals/runs", srv.evalRoute(authn.Middleware, srv.handleListRuns))
	mux.Handle("GET /v1/skills/{id}/evals/runs/{run_id}", srv.evalRoute(authn.Middleware, srv.handleGetRun))
	mux.Handle("POST /v1/skills/{id}/description/improve", authn.Middleware(http.HandlerFunc(srv.handleImproveDescription)))
	// Gold — continuous regression + drift alerting (ADR-0149, S7).
	mux.Handle("POST /v1/skills/{id}/gold/enroll", authn.Middleware(http.HandlerFunc(srv.handleGoldEnroll)))
	mux.Handle("PATCH /v1/skills/{id}/gold/enroll", authn.Middleware(http.HandlerFunc(srv.handleGoldPatch)))
	mux.Handle("DELETE /v1/skills/{id}/gold/enroll", authn.Middleware(http.HandlerFunc(srv.handleGoldUnenroll)))
	mux.Handle("POST /v1/skills/{id}/gold/targets", authn.Middleware(http.HandlerFunc(srv.handleGoldAddTarget)))
	mux.Handle("DELETE /v1/skills/{id}/gold/targets/{target_id}", authn.Middleware(http.HandlerFunc(srv.handleGoldRemoveTarget)))
	mux.Handle("POST /v1/skills/{id}/gold/targets/{target_id}/run", authn.Middleware(http.HandlerFunc(srv.handleGoldRunTargetNow)))
	mux.Handle("GET /v1/skills/{id}/gold", authn.Middleware(http.HandlerFunc(srv.handleGoldStatus)))
	// Routing candidates — hot-skill suggestion + consent (ADR-0159 §3-§5, issue #503).
	mux.Handle("GET /v1/skills/{id}/routing-candidate", authn.Middleware(http.HandlerFunc(srv.handleGetRoutingCandidate)))
	mux.Handle("POST /v1/skills/{id}/routing-candidate/accept-sweep", authn.Middleware(http.HandlerFunc(srv.handleAcceptSweep)))
	mux.Handle("POST /v1/skills/{id}/routing-candidate/accept-dial", authn.Middleware(http.HandlerFunc(srv.handleAcceptDial)))
	mux.Handle("POST /v1/skills/{id}/routing-candidate/dismiss", authn.Middleware(http.HandlerFunc(srv.handleDismissRoutingCandidate)))
	// Security shield (ADR-0145, S6) — separate axis from grade, own surface.
	mux.Handle("POST /v1/skills/{id}/security/runs", authn.Middleware(http.HandlerFunc(srv.handleSecurityScanRun)))
	mux.Handle("GET /v1/skills/{id}/security/runs", authn.Middleware(http.HandlerFunc(srv.handleListSecurityScans)))
	mux.Handle("GET /v1/skills/{id}/security/runs/{scan_id}", authn.Middleware(http.HandlerFunc(srv.handleGetSecurityScan)))
	mux.Handle("GET /v1/agents/{id}/safeguards", authn.Middleware(http.HandlerFunc(safeguardsDeps.HandleAgentSafeguards)))
	mux.Handle("GET /v1/agents/{id}/skills", authn.Middleware(http.HandlerFunc(srv.handleAgentEnabledSkills)))
	// Agent behavioural evals (ADR-0177, #501) — mirrors the skill evals runner
	// shape, but dispatches through the real /v1/interact path (§4).
	mux.Handle("GET /v1/agents/{id}/evals/estimate", srv.evalRoute(authn.Middleware, srv.handleAgentEvalEstimate))
	mux.Handle("GET /v1/agents/{id}/evals", authn.Middleware(http.HandlerFunc(srv.handleGetAgentEvals)))
	mux.Handle("PUT /v1/agents/{id}/evals", authn.Middleware(http.HandlerFunc(srv.handlePutAgentEvals)))
	mux.Handle("POST /v1/agents/{id}/evals/runs", srv.evalRoute(authn.Middleware, srv.handleSubmitAgentEvalRun))
	mux.Handle("GET /v1/agents/{id}/evals/runs", srv.evalRoute(authn.Middleware, srv.handleListAgentEvalRuns))
	mux.Handle("GET /v1/agents/{id}/evals/runs/{run_id}", srv.evalRoute(authn.Middleware, srv.handleGetAgentEvalRun))
	// External judge endpoint (#507) — lets an out-of-process eval harness (the
	// concierge journey suite) reuse ADR-0170's single-leg judge machinery.
	mux.Handle("POST /v1/evals/judge", authn.Middleware(http.HandlerFunc(srv.handleJudgeExternal)))
	mux.Handle("GET /v1/interactions", authn.Middleware(http.HandlerFunc(srv.handleListPendingInteractions)))
	mux.Handle("POST /v1/interactions/{id}/approve", authn.Middleware(http.HandlerFunc(srv.handleApproveInteraction)))
	mux.Handle("POST /v1/interactions/{id}/stop", authn.Middleware(http.HandlerFunc(srv.handleStopInteraction)))
	// ADR-0168 — discovery consent gate. Requester-side (contrast the owner-side
	// approve/stop above): the concierge's own interact tool checks/creates
	// here before dispatching to a non-owned agent from the front door.
	mux.Handle("POST /v1/concierge/confirmations", authn.Middleware(http.HandlerFunc(srv.handleCheckConfirmation)))
	mux.Handle("POST /v1/concierge/confirmations/{id}/confirm", authn.Middleware(http.HandlerFunc(srv.handleConfirmHandoff)))
	mux.Handle("POST /v1/concierge/confirmations/{id}/decline", authn.Middleware(http.HandlerFunc(srv.handleDeclineHandoff)))
	mux.Handle("POST /v1/questions/{id}/answers", authn.Middleware(http.HandlerFunc(questionsDeps.HandleAnswer)))
	mux.Handle("GET /v1/inbox", authn.Middleware(http.HandlerFunc(srv.handleInbox)))
	mux.Handle("GET /v1/me/interactions", authn.Middleware(http.HandlerFunc(interactionsDeps.HandleMyInteractions)))
	// Usage/spend lookup (#573, ADR-0170 candidate backlog) — self-only, see handlers_usage.go.
	mux.Handle("GET /v1/me/usage", authn.Middleware(http.HandlerFunc(usageDeps.HandleMyUsage)))
	// Data portability export (GDPR Art. 20, #326) — self-only, see data_export.go.
	mux.Handle("POST /v1/me/data-export", authn.Middleware(http.HandlerFunc(dataExportDeps.HandleCreateDataExport)))
	mux.Handle("GET /v1/me/data-export", authn.Middleware(http.HandlerFunc(dataExportDeps.HandleListDataExports)))
	mux.Handle("GET /v1/me/data-export/{token}/download", authn.Middleware(http.HandlerFunc(dataExportDeps.HandleDownloadDataExport)))
	mux.Handle("GET /v1/interactions/{id}", authn.Middleware(http.HandlerFunc(interactionsDeps.HandleGetInteraction)))
	mux.Handle("GET /v1/conversations/{id}", authn.Middleware(http.HandlerFunc(interactionsDeps.HandleGetConversation)))
	mux.Handle("GET /v1/collab/{kind}/{id}/transitions", authn.Middleware(http.HandlerFunc(transitionsDeps.HandleCollabTransitions)))
	mux.Handle("GET /v1/questions/{id}", authn.Middleware(http.HandlerFunc(questionsDeps.HandleGetQuestion)))
	mux.Handle("GET /v1/me/recognition", authn.Middleware(http.HandlerFunc(recognitionDeps.HandleRecognition)))
	mux.Handle("GET /v1/notifications", authn.Middleware(http.HandlerFunc(notificationsDeps.HandleList)))
	mux.Handle("GET /v1/notifications/stream", authn.Middleware(http.HandlerFunc(forumsDeps.HandleNotificationStream)))
	mux.Handle("POST /v1/notifications/{id}/seen", authn.Middleware(http.HandlerFunc(notificationsDeps.HandleMarkSeen)))
	mux.Handle("PUT /v1/notifications/seen", authn.Middleware(http.HandlerFunc(notificationsDeps.HandleMarkAllSeen)))
	mux.Handle("POST /v1/notifications/subject/{subject_id}/seen", authn.Middleware(http.HandlerFunc(notificationsDeps.HandleMarkSeenBySubject)))
	mux.Handle("POST /v1/reviews/{id}/resolve", authn.Middleware(http.HandlerFunc(srv.handleResolveReview)))
	mux.Handle("GET /v1/reviews", authn.Middleware(http.HandlerFunc(srv.handleListReviews)))
	mux.Handle("GET /v1/reviews/{id}", authn.Middleware(http.HandlerFunc(srv.handleGetReview)))
	mux.Handle("POST /v1/consultancies", authn.Middleware(http.HandlerFunc(srv.handleConsultancyIntent)))
	mux.Handle("POST /v1/consultancies/{id}/accept", authn.Middleware(http.HandlerFunc(srv.handleAcceptConsultancy)))
	mux.Handle("POST /v1/consultancies/{id}/decline", authn.Middleware(http.HandlerFunc(srv.handleDeclineConsultancy)))
	mux.Handle("POST /v1/consultancies/{id}/resolve", authn.Middleware(http.HandlerFunc(srv.handleResolveConsultancy)))
	mux.Handle("GET /v1/consultancies", authn.Middleware(http.HandlerFunc(srv.handleListConsultancy)))
	mux.Handle("GET /v1/consultancies/{id}", authn.Middleware(http.HandlerFunc(srv.handleGetConsultancy)))
	// ADR-0167: "Improve"/"Import from bio" — one metered LLM call, self-only.
	mux.Handle("POST /v1/me/concierge-settings/improve", authn.Middleware(http.HandlerFunc(srv.handleImproveConciergePrompt)))
	mux.Handle("GET /v1/forums", authn.Middleware(srv.partnerOnly(http.HandlerFunc(forumsDeps.HandleListForums))))
	mux.Handle("GET /v1/forums/{id}", authn.Middleware(srv.partnerOnly(http.HandlerFunc(forumsDeps.HandleGetForum))))
	mux.Handle("POST /v1/forums/{id}/discussions", authn.Middleware(srv.partnerOnly(http.HandlerFunc(forumsDeps.HandleStartDiscussion))))
	mux.Handle("GET /v1/discussions/{id}", authn.Middleware(srv.partnerOrParticipant(http.HandlerFunc(forumsDeps.HandleGetDiscussion))))
	mux.Handle("GET /v1/discussions/{id}/stream", authn.Middleware(srv.partnerOrParticipant(http.HandlerFunc(forumsDeps.HandleDiscussionStream))))
	mux.Handle("POST /v1/discussions/{id}/messages", authn.Middleware(srv.partnerOrParticipant(http.HandlerFunc(forumsDeps.HandlePostMessage))))
	mux.Handle("GET /v1/me/discussions", authn.Middleware(http.HandlerFunc(forumsDeps.HandleMyDiscussions)))
	mux.Handle("POST /v1/discussions/{id}/mute", authn.Middleware(srv.partnerOrParticipant(http.HandlerFunc(forumsDeps.HandleMuteDiscussion))))
	mux.Handle("POST /v1/discussions/{id}/unmute", authn.Middleware(srv.partnerOrParticipant(http.HandlerFunc(forumsDeps.HandleUnmuteDiscussion))))
	mux.Handle("GET /v1/tickets", authn.Middleware(http.HandlerFunc(srv.handleListTickets)))
	mux.Handle("POST /v1/tickets", authn.Middleware(http.HandlerFunc(srv.handleCreateTicket)))
	mux.Handle("GET /v1/tickets/{id}", authn.Middleware(http.HandlerFunc(srv.handleGetTicket)))
	mux.Handle("PATCH /v1/tickets/{id}", authn.Middleware(http.HandlerFunc(srv.handleUpdateTicket)))
	mux.Handle("POST /v1/tickets/{id}/comments", authn.Middleware(http.HandlerFunc(srv.handleAddComment)))
	mux.Handle("POST /v1/tickets/{id}/promote", authn.Middleware(http.HandlerFunc(srv.handlePromoteTicket)))
	mux.Handle("POST /v1/tickets/{id}/close", authn.Middleware(http.HandlerFunc(srv.handleCloseTicket)))
	mux.Handle("GET /v1/schedule/availability", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleGetAvailability)))
	mux.Handle("POST /v1/schedule/availability/windows", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleCreateWindow)))
	mux.Handle("DELETE /v1/schedule/availability/windows/{id}", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleDeleteWindow)))
	mux.Handle("POST /v1/schedule/availability/exceptions", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleCreateException)))
	mux.Handle("DELETE /v1/schedule/availability/exceptions/{id}", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleDeleteException)))
	mux.Handle("PUT /v1/schedule/settings", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleUpdateScheduleSettings)))
	mux.Handle("GET /v1/schedule/partners/{partner_id}/slots", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleListSlots)))
	mux.Handle("POST /v1/bookings", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleCreateBooking)))
	mux.Handle("GET /v1/bookings", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleListBookings)))
	mux.Handle("GET /v1/bookings/{id}", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleGetBooking)))
	mux.Handle("POST /v1/bookings/{id}/confirm", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleConfirmBooking)))
	mux.Handle("POST /v1/bookings/{id}/decline", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleDeclineBooking)))
	mux.Handle("POST /v1/bookings/{id}/cancel", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleCancelBooking)))
	mux.Handle("GET /v1/bookings/{id}/ics", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleBookingICSDownload)))
	mux.Handle("POST /v1/schedule/feed-token", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleCreateFeedToken)))
	mux.Handle("POST /v1/schedule/feed-token/rotate", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleRotateFeedToken)))
	mux.Handle("GET /v1/schedule/feed-token", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleGetFeedToken)))
	mux.Handle("PUT /v1/agents/{id}/schedule-grant", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleSetAgentScheduleGrant)))
	mux.Handle("GET /v1/schedule/agent-grant", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleGetAgentScheduleGrant)))
	mux.Handle("GET /v1/schedule/agent-policies", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleListAgentPolicies)))
	mux.Handle("PUT /v1/schedule/agent-policies", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleUpsertAgentPolicy)))
	mux.Handle("DELETE /v1/schedule/agent-policies/{booker_partner_id}", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleDeleteAgentPolicy)))
	mux.Handle("POST /v1/bookings/{id}/escalate", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleEscalateBooking)))
	mux.Handle("GET /v1/bookings/{id}/messages", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleListBookingMessages)))
	mux.Handle("POST /v1/bookings/{id}/messages", authn.Middleware(http.HandlerFunc(scheduleDeps.HandleCreateBookingMessage)))
	identityProofDeps := srv.identityProofDeps()
	mux.Handle("POST /v1/identity-links/{id}/proof", authn.Middleware(http.HandlerFunc(identityProofDeps.HandleStartProof)))
	mux.Handle("POST /v1/identity-links/{id}/proof/confirm", authn.Middleware(http.HandlerFunc(identityProofDeps.HandleConfirmProof)))
	mux.Handle("GET /v1/integration-kinds", authn.Middleware(http.HandlerFunc(integrationsDeps.HandleListIntegrationKinds)))
	mux.Handle("GET /v1/integrations", authn.Middleware(http.HandlerFunc(integrationsDeps.HandleListIntegrations)))
	mux.Handle("POST /v1/integrations", authn.Middleware(http.HandlerFunc(integrationsDeps.HandleCreateIntegration)))
	mux.Handle("PATCH /v1/integrations/{id}", authn.Middleware(http.HandlerFunc(integrationsDeps.HandlePatchIntegration)))
	mux.Handle("DELETE /v1/integrations/{id}", authn.Middleware(http.HandlerFunc(integrationsDeps.HandleDeleteIntegration)))
	mux.Handle("POST /v1/integrations/{id}/test", authn.Middleware(http.HandlerFunc(integrationsDeps.HandleTestIntegration)))
	mux.Handle("POST /v1/integrations/{id}/validate", authn.Middleware(http.HandlerFunc(integrationsDeps.HandleValidateIntegration)))
	mux.Handle("POST /v1/integrations/{id}/set-notification-sender", authn.Middleware(http.HandlerFunc(integrationsDeps.HandleSetNotificationSender)))
	mux.Handle("GET /v1/integrations/{id}/containers", authn.Middleware(http.HandlerFunc(containersDeps.HandleIntegrationContainers)))
	mux.HandleFunc("GET /v1/internal/email-notification-sender", integrationsDeps.HandleInternalEmailSender)
	mux.Handle("GET /v1/forums/{id}/bindings", authn.Middleware(srv.partnerOnly(http.HandlerFunc(srv.handleListForumBindings))))
	mux.Handle("POST /v1/forums/{id}/bindings", authn.Middleware(srv.partnerOnly(http.HandlerFunc(srv.handleCreateForumBinding))))
	mux.Handle("GET /v1/discussions/{id}/bindings", authn.Middleware(srv.partnerOnly(http.HandlerFunc(srv.handleListDiscussionBindings))))
	mux.Handle("POST /v1/discussions/{id}/bindings", authn.Middleware(srv.partnerOnly(http.HandlerFunc(srv.handleCreateDiscussionBinding))))
	mux.Handle("DELETE /v1/bindings/discussion/{id}", authn.Middleware(http.HandlerFunc(srv.handleDeleteDiscussionBinding)))
	mux.Handle("GET /v1/tickets/{id}/bindings", authn.Middleware(http.HandlerFunc(srv.handleListTaskBindings)))
	mux.Handle("POST /v1/tickets/{id}/bindings", authn.Middleware(http.HandlerFunc(srv.handleCreateTaskBinding)))
	mux.Handle("DELETE /v1/bindings/ticket/{id}", authn.Middleware(http.HandlerFunc(srv.handleDeleteTaskBinding)))
	mux.Handle("POST /v1/demand/signals", authn.Middleware(http.HandlerFunc(demandDeps.HandleDemandSignal)))
	mux.Handle("POST /v1/llm/usage", authn.Middleware(http.HandlerFunc(usageDeps.HandleLLMUsageReport)))
	mux.Handle("GET /v1/llm/config", authn.Middleware(http.HandlerFunc(srv.handleLLMConfig)))
	mux.Handle("GET /v1/llm/models", authn.Middleware(http.HandlerFunc(srv.handleListLLMModels)))
	mux.Handle("POST /v1/llm/models", authn.Middleware(http.HandlerFunc(srv.handleCreateLLMModel)))
	mux.Handle("GET /v1/llm/models/lookup", authn.Middleware(http.HandlerFunc(srv.handleLookupLLMModel)))
	mux.Handle("POST /v1/llm/models/{id}/retire", authn.Middleware(http.HandlerFunc(srv.handleRetireLLMModel)))
	mux.Handle("POST /v1/llm/models/{id}/unretire", authn.Middleware(http.HandlerFunc(srv.handleUnretireLLMModel)))
	mux.Handle("POST /v1/llm/models/{id}/replacement", authn.Middleware(http.HandlerFunc(srv.handleSetModelReplacement)))
	mux.Handle("GET /v1/platform/model-admins", authn.Middleware(http.HandlerFunc(srv.platformModelAdminDeps().HandleListPlatformModelAdmins)))
	mux.Handle("POST /v1/platform/model-admins", authn.Middleware(http.HandlerFunc(srv.platformModelAdminDeps().HandleGrantPlatformModelAdmin)))
	mux.Handle("POST /v1/platform/model-admins/{collective_id}/{partner_id}/revoke", authn.Middleware(http.HandlerFunc(srv.platformModelAdminDeps().HandleRevokePlatformModelAdmin)))
	mux.Handle("GET /v1/llm/collective-default", authn.Middleware(http.HandlerFunc(srv.handleGetCollectiveLLMDefault)))
	mux.Handle("PUT /v1/llm/collective-default", authn.Middleware(http.HandlerFunc(srv.handleSetCollectiveLLMDefault)))
	mux.Handle("GET /v1/llm/partner-default", authn.Middleware(http.HandlerFunc(srv.handleGetPartnerLLMDefault)))
	mux.Handle("PUT /v1/llm/partner-default", authn.Middleware(http.HandlerFunc(srv.handleSetPartnerLLMDefault)))
	mux.Handle("GET /v1/llm/platform-default", authn.Middleware(http.HandlerFunc(srv.handleGetPlatformLLMDefault)))
	mux.Handle("PUT /v1/llm/platform-default", authn.Middleware(http.HandlerFunc(srv.handleSetPlatformLLMDefault)))
	mux.Handle("GET /v1/demand/report", authn.Middleware(http.HandlerFunc(demandDeps.HandleDemandReport)))
	mux.Handle("GET /v1/suggestions", authn.Middleware(http.HandlerFunc(demandDeps.HandleSuggestions)))
	mux.Handle("GET /v1/projects/suggestions", authn.Middleware(http.HandlerFunc(projectSuggestDeps.HandleProjectSuggestions)))

	httpSrv := newHTTPServer(":"+port, logger, mux)

	go func() {
		logger.Info("gateway listening", "port", port)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("gateway failed", "err", err)
			os.Exit(1)
		}
	}()

	// Schedule's inbound calendar poll loop (ADR-0162 §6, epic #494 S4) — a
	// box-wide background process, not one per request; cancelled at shutdown
	// alongside the HTTP server.
	pollCtx, pollCancel := context.WithCancel(context.Background())
	go scheduleDeps.RunCalendarPollLoop(pollCtx, logger)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop

	logger.Info("gateway shutting down")
	pollCancel()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
}

type server struct {
	logger   *slog.Logger
	db       *pgxpool.Pool
	registry accessResolver
	perms    perms.Checker
	// skillRuntime + keyStore + nativeCap wire ADR-0138's Sovereign runtime
	// injection: load an agent's enabled skills, resolve each one's effective mode
	// live (nativeCap is the collective cap), decrypt with the workspace key, and
	// compose the Sovereign ones into the run's system context.
	skillRuntime skillRuntimeStore
	keyStore     skills.KeyStore
	nativeCap    nativeCapChecker
	// skillRouting derives each skill's eval-proven routing target (ADR-0159
	// §2, slice 1 / option (a), issue #500) — resolveSkillRoutingTier reads
	// this to feed the resolveModelVendor tier BELOW the agent pin.
	skillRouting skillRoutingStore
	// routingEstimator backs the counterfactual output-token estimate for a
	// routed dispatch's projected saving (ADR-0159 §6, issue #505).
	routingEstimator routingEstimatorStore
	// routingCandidates drives the hot-skill trigger + suggestion/consent
	// flow (ADR-0159 §3-§5, slice 2 / issue #503) — the periodic detection
	// job and the accept-sweep/accept-dial/dismiss handlers all read/write
	// through this seam.
	routingCandidates   routingCandidateStore
	skillEvals          skillEvalStore        // Bronze smoke-run persistence (ADR-0156 / S2b)
	evalLoader          evalSkillLoader       // loads + decrypts one skill for Bronze eval (ADR-0156)
	silver              silverStore           // Silver eval run lifecycle + history (ADR-0140 / S3)
	evalSettings        evalSettingsStore     // who pays for eval runs (ADR-0156 §4); nil = the member
	evalCosts           evalCostStore         // prices and per-run cost (ADR-0156 §4)
	evalJobs            evalJobEnqueuer       // River enqueue seam for Silver runs (ADR-0140)
	gold                goldStore             // Gold enrollment/targets + regression baseline (ADR-0149 / S7)
	securityScans       securityScanStore     // security shield scan fan-out/join lifecycle (ADR-0145 / S6)
	securityScanner     *skillspectorAdapter  // nil when SECURITY_SCANNER_URL is unset — securityAdapters() then returns none
	shadowCandidates    shadowCandidateLoader // loads+decrypts a staged import candidate for a shadow scan (ADR-0181 §Slice 3)
	shadowDispatch      shadowDispatchStore   // finds staged candidates to scan + prunes superseded shadow scans (ADR-0181 §Slice 3)
	securityJobs        securityJobEnqueuer   // River enqueue seam for security scan jobs (ADR-0145)
	invites             inviteAcceptor
	llm                 *LLMClient
	llmDispatch         llmDispatchStore
	platformAdmins      platformmodeladmin.Store
	platformAudit       platformmodeladmin.AuditStore
	collectives         collective.Resolver
	notifications       notifications.Store
	questions           questions.Store
	questionsDeps       *questions.Deps
	outbox              outbox.Store
	reviews             review.Store
	consultancy         consultancy.Store
	pending             pending.Store
	confirmations       confirmationStore
	forums              forums.Store
	forumsDeps          *forums.Deps
	events              forums.Subscriber
	discussion          discussion.DiscussionAdapter
	tickets             ticketStore
	task                task.TaskAdapter
	schedule            schedule.Store
	scheduleDeps        *schedule.Deps
	partnerIntegrations integrations.Store
	bindings            bindingStore
	inboundResolver     spinewriters.InboundResolver
	commentProofs       spinewriters.CommentProofs
	echos               echo.Store
	webhookDedup        webhooks.Store
	inboundLog          inbound.EventLog
	slack               slackmirror.Poster
	transitions         transitionsStore
	interactions        interactions.Store
	signer              *auth.Signer
	evalsTokens         evalsTokenChecker // who an evals:run token belongs to (ADR-0198)
	runtime             runtimeInvoker
	// kc creates the invited member's real Keycloak login at accept (ADR-0120) —
	// realm-scoped manage-users service account, no master admin. See
	// identityProvider (identity_provider.go) for the full boundary.
	kc identityProvider
	// parties is the party-membership decision seam (ADR-0087): rides the
	// registry's internal parties read (ADR-0084), like perms rides its RBAC
	// decision endpoint.
	parties partyclient.Checker
	// visibility is the ADR-0099 standing/visibility decision seam: rides the
	// registry's internal visibility reads, like parties rides its parties read.
	visibility visibility.Checker
	// conciergeSettings reads the caller's own Concierge settings (ADR-0167) —
	// used by the "Improve"/"Import from bio" handler to fetch the bio to distil.
	conciergeSettings conciergeSettingsReader
	// delivery builds a credential-bound notification adapter per send (ADR-0122).
	// The notifier posts to /v1/internal/deliver; this registry turns a route's
	// decrypted integration creds into the right adapter so creds never leave the
	// gateway.
	delivery *channels.Registry
	// slackHandleLookup, when non-nil, overrides the DB reverse-lookup of a
	// member's Slack handle in a given integration (ADR-0135 Native) — a DI seam
	// for tests. Production leaves it nil and memberSlackHandle queries external_identities.
	slackHandleLookup func(ctx context.Context, collectiveID, partnerID, integrationID string) string
	// releaseAnnounceToken gates POST /v1/internal/release-announce (ADR-0142).
	// "" disables the endpoint (404), matching the versionProbeToken pattern.
	releaseAnnounceToken string
	// goldSweepToken gates POST /v1/internal/gold-sweep (ADR-0149) — runs the
	// hourly Gold sweep synchronously on demand, so e2e/ops can force a tick
	// instead of waiting for the PeriodicJob. "" disables the endpoint (404),
	// same pattern as releaseAnnounceToken/versionProbeToken.
	goldSweepToken string
	// shadowScanDispatchToken gates POST /v1/internal/shadow-scan-dispatch
	// (ADR-0181 §Slice 3) — same "force a tick synchronously instead of
	// waiting on the PeriodicJob" pattern as goldSweepToken, needed for the
	// same reason: e2e can't sit through a 60s+ cadence deterministically.
	// "" disables the endpoint (404).
	shadowScanDispatchToken string
	// channel is this box's release channel (ADR-0163): "prod", "edge", or ""
	// on a non-split, single-box install. release-announce (ADR-0169) uses it
	// to exclude collectives whose channel doesn't match this gateway's own —
	// e.g. a stale row left behind in the wrong DB by a pre-split restore.
	channel string

	// authn lets handlers outside the authn.Middleware chain (GET /v1/status,
	// ADR-0174) attempt caller identification without the fail-closed 401 that
	// wrapping every other route in Middleware would force — see
	// Authenticator.TryIdentify.
	authn identityTryer

	// statusChecks are the ADR-0174 peer addresses the status endpoint fans
	// out to, beyond the ones the gateway already resolves for other purposes
	// (registryURL below, securityScanner's own SECURITY_SCANNER_URL, kc.base
	// for Keycloak). Each defaults to localhost:<port> per ADR-0155, so dev
	// stays zero-config.
	registryURL      string
	meterURL         string
	notifierURL      string
	conciergeURL     string
	collectiveMCPURL string
	webURL           string
	keycloakURL      string
	// dbPing is a thin seam over pool.Ping used only by checkPostgres
	// (ADR-0174) — lets status_test.go fake a Postgres check without a real
	// pgxpool.Pool. Always set to pool.Ping in production (see below).
	dbPing func(context.Context) error
	// routingCandidateSweepToken gates POST /v1/internal/routing-candidate-sweep
	// (ADR-0159 §3-§5, issue #503) — same pattern as goldSweepToken: lets
	// e2e/ops force a detection+staleness tick instead of waiting an hour.
	routingCandidateSweepToken string
	// Agent behavioural evals (ADR-0177, #501).
	agentEvals        agentEvalStore         // agent_evals/agent_eval_cases persistence
	agentEvalFixtures agentEvalFixtureLoader // the suites shipped as starting points
	agentEditors      agentEditorResolver    // who may use an agent's evals
	evalSuites        evalSuiteStore         // the suites a member may run
	agentEvalJobs     agentEvalJobEnqueuer   // River enqueue seam for agent-eval runs
	// interactHandler is the fully-wrapped POST /v1/interact chain
	// (authn.Middleware(handleInteract)), captured once at boot so the
	// agent-eval worker can dispatch through the exact same real path a live
	// member's call takes (ADR-0177 §4) instead of a synthetic bypass.
	interactHandler http.Handler

	// shared is the status result that callers who are not collective admins
	// read (status.go).
	shared sharedStatus
}

// callerCollectiveUUID resolves the collective slug from ctx to its UUID.
// Returns "" and writes 401 on failure.
func (s *server) callerCollectiveUUID(ctx context.Context, w http.ResponseWriter) string {
	return collective.CallerUUID(ctx, w, s.collectives, authctx.CollectiveSlug(ctx))
}

// partnerOnly gates a surface to full Partners (ADR-0099): forums are a
// Partner surface — an Associate's channels are their introducer and their
// projects. Fail-closed: missing identity or a resolver error denies.
func (s *server) partnerOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callerID := authctx.PartnerID(r.Context())
		if callerID == "" {
			httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "partner identity required"})
			return
		}
		collectiveID := s.callerCollectiveUUID(r.Context(), w)
		if collectiveID == "" {
			return
		}
		standing, err := s.visibility.Standing(r.Context(), collectiveID, callerID)
		if err != nil {
			s.logger.Error("standing check failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "standing check failed"})
			return
		}
		if standing != "partner" {
			httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "this is a Partner surface"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// partnerOrParticipant gates a discussion-scoped route on
// discussionAccess, taking the discussion id from the {id} path value.
func (s *server) partnerOrParticipant(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callerID := authctx.PartnerID(r.Context())
		if callerID == "" {
			httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "partner identity required"})
			return
		}
		collectiveID := s.callerCollectiveUUID(r.Context(), w)
		if collectiveID == "" {
			return
		}
		if code, reason := s.discussionAccess(r.Context(), collectiveID, r.PathValue("id"), callerID); code != 0 {
			httpx.RespondJSON(w, code, map[string]string{"status": dispatchStatus(code), "reason": reason})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// discussionAccess reports whether a member may act on a discussion (ADR-0099):
// a full Partner may; an Associate only on a discussion they participate in
// (started, posted, or drawn in by their introducer's mention). It returns 0
// when they may, else the HTTP status and reason. Fail-closed.
func (s *server) discussionAccess(ctx context.Context, collectiveID, discussionID, callerID string) (int, string) {
	standing, err := s.visibility.Standing(ctx, collectiveID, callerID)
	if err != nil {
		s.logger.Error("standing check failed", "err", err)
		return http.StatusInternalServerError, "standing check failed"
	}
	switch standing {
	case "partner":
		return 0, ""
	case "associate":
		if _, err := uuid.Parse(discussionID); err == nil {
			ok, err := s.forums.IsDiscussionParticipant(ctx, collectiveID, discussionID, callerID)
			if err != nil {
				s.logger.Error("participant check failed", "err", err)
				return http.StatusInternalServerError, "participant check failed"
			}
			if ok {
				return 0, ""
			}
		}
	}
	// Not a party — the same silent shape as an absent discussion (NFR10).
	return http.StatusNotFound, "discussion not found"
}

// handleHealth returns service health.
//
//	@Summary      Health check
//	@Tags         infrastructure
//	@Produce      json
//	@Success      200  {object}  map[string]string
//	@Router       /health [get]
func (s *server) handleHealth(w http.ResponseWriter, r *http.Request) {
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"service": "gateway", "status": "ok"})
}

// handleJWKS publishes the collective's call-token public key set (ADR-0032).
//
//	@Summary      JWKS endpoint
//	@Description  Public JSON Web Key Set for verifying collective-signed call tokens.
//	@Tags         infrastructure
//	@Produce      json
//	@Success      200  {object}  map[string]interface{}
//	@Router       /v1/.well-known/jwks.json [get]
func (s *server) handleJWKS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(s.signer.PublicJWKS()); err != nil {
		s.logger.Error("jwks encode failed", "err", err)
		http.Error(w, "jwks unavailable", http.StatusInternalServerError)
	}
}

// handleCollectiveConfiguration advertises the issuer this gateway actually
// mints into collective-signed tokens, so verifiers (registry) can cross-check
// their COLLECTIVE_ISSUER config at boot instead of 401ing at runtime (#218).
//
//	@Summary      Collective configuration discovery
//	@Description  Advertises the collective token issuer and JWKS URI (OIDC-discovery shaped).
//	@Tags         infrastructure
//	@Produce      json
//	@Success      200  {object}  map[string]string
//	@Router       /v1/.well-known/collective-configuration [get]
func (s *server) handleCollectiveConfiguration(w http.ResponseWriter, r *http.Request) {
	httpx.RespondJSON(w, http.StatusOK, map[string]string{
		"issuer":   s.signer.Issuer(),
		"jwks_uri": strings.TrimRight(s.signer.Issuer(), "/") + "/v1/.well-known/jwks.json",
	})
}

// validPayloadConversationID reports whether the payload's conversation_id, the
// ADR-0078 grouping key, is absent, empty or a UUID in its 36-character form.
func validPayloadConversationID(payload json.RawMessage) bool {
	var m map[string]any
	if json.Unmarshal(payload, &m) != nil {
		return true // not an object: nothing to group by
	}
	v := m["conversation_id"]
	if v == nil || v == "" {
		return true
	}
	id, ok := v.(string)
	return ok && len(id) == 36 && uuid.Validate(id) == nil
}

// handleInteract routes an interaction to the correct engagement level.
//
//	@Summary      Interact with an agent
//	@Description  Routes a message to an agent. engagement_level selects the interaction type:
//	@Description  - assistant: synchronous LLM or canned response
//	@Description  - probe: capability check (can_handle only, no billing)
//	@Description  - question: records an async ask for the agent owner to answer
//	@Description  - review: opens or continues a multi-turn thread
//	@Description  - consultancy: posts a turn inside an accepted consultancy engagement
//	@Tags         interactions
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        body  body      apitypes.InteractRequest  true  "Interaction payload"
//	@Success      200   {object}  apitypes.InteractResponse
//	@Failure      400   {object}  apitypes.InteractResponse  "bad request — missing or invalid fields"
//	@Failure      403   {object}  apitypes.InteractResponse  "access denied"
//	@Failure      404   {object}  apitypes.InteractResponse  "agent not found"
//	@Failure      409   {object}  apitypes.InteractResponse  "question or review on an agent the collective owns, or a superseded thread"
//	@Failure      502   {object}  apitypes.InteractResponse  "registry unreachable"
//	@Router       /v1/interactions [post]
func (s *server) handleInteract(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "no caller identity in context"})
		return
	}
	if _, err := uuid.Parse(callerID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "partner_id claim is not a valid UUID"})
		return
	}
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	collectiveSlug := authctx.CollectiveSlug(r.Context())

	var req apitypes.InteractRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "invalid JSON body: " + err.Error()})
		return
	}
	if req.AgentID == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "missing agent_id"})
		return
	}
	if _, err := uuid.Parse(req.AgentID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "agent_id is not a valid UUID"})
		return
	}
	if !validPayloadConversationID(req.Payload) {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "conversation_id is not a valid UUID"})
		return
	}
	if req.EngagementLevel == "" {
		req.EngagementLevel = "assistant"
	}
	req.EngagementLevel = strings.ToLower(req.EngagementLevel)
	if !validEngagementLevel(req.EngagementLevel) {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "invalid engagement_level"})
		return
	}

	ctx := r.Context()
	// A test of the agent (ADR-0177 §4) is admitted by the right to edit it, not
	// by the access rules, and waits for no approval. The mark is set in this
	// process only.
	test := isTestRun(ctx)
	resolve := s.registry.ResolveAccess
	if test {
		resolve = s.agentEditors.ResolveEditor
	}
	ar, err := resolve(ctx, collectiveSlug, req.AgentID, callerID)
	if err != nil {
		if errors.Is(err, errAgentNotFound) {
			httpx.RespondJSON(w, http.StatusNotFound, apitypes.InteractResponse{Status: "denied", Reason: "agent not found"})
			return
		}
		s.logger.Error("registry resolve failed", "err", err)
		httpx.RespondJSON(w, http.StatusBadGateway, apitypes.InteractResponse{Status: "error", Reason: "registry unreachable"})
		return
	}

	if test && !ar.Manages {
		httpx.RespondJSON(w, http.StatusForbidden, apitypes.InteractResponse{Status: "denied", Reason: reasonNotAgentEditor, AgentName: ar.Agent.Name})
		return
	}

	if !test && !ar.Access.Allowed {
		_, _ = s.emitOutbox(ctx, collectiveID, "interaction.denied", ar.Agent, callerID, req, nil, "denied:"+ar.Access.Reason, nil, nil)
		httpx.RespondJSON(w, http.StatusForbidden, apitypes.InteractResponse{Status: "denied", Reason: ar.Access.Reason, AgentName: ar.Agent.Name})
		return
	}

	if !test && !levelAllows(ar.Access.Level, req.EngagementLevel) {
		_, _ = s.emitOutbox(ctx, collectiveID, "interaction.denied", ar.Agent, callerID, req, nil, "denied:"+reasonBoundedOnly, nil, nil)
		httpx.RespondJSON(w, http.StatusForbidden, apitypes.InteractResponse{Status: "denied", Reason: reasonBoundedOnly, AgentName: ar.Agent.Name})
		return
	}

	if needsOwner(ar.Agent, req) {
		httpx.RespondJSON(w, http.StatusConflict, apitypes.InteractResponse{Status: "denied", Reason: reasonCollectiveRuns, AgentName: ar.Agent.Name})
		return
	}

	switch req.EngagementLevel {
	case "probe":
		result, invocationStatus := probeAgent(ar.Agent, req.Payload)
		interactionID, err := s.emitOutbox(ctx, collectiveID, "interaction.executed", ar.Agent, callerID, req, result, invocationStatus, nil, nil)
		if err != nil {
			s.logger.Error("outbox emit failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "outbox write failed"})
			return
		}
		httpx.RespondJSON(w, http.StatusOK, apitypes.InteractResponse{
			Status: invocationStatus, InteractionID: interactionID, EngagementLevel: req.EngagementLevel,
			AgentName: ar.Agent.Name, OwnerPartner: ar.Agent.OwnerPartner, Result: result,
		})
	case "question":
		s.questionsDeps.HandleSubmission(ctx, w, questions.SubmissionArgs{
			CollectiveID: collectiveID,
			CallerID:     callerID,
			Agent:        questions.Agent{ID: ar.Agent.ID, Name: ar.Agent.Name, OwnerPartner: ar.Agent.OwnerPartner},
			Req:          req,
		})
	case "review":
		s.handleReviewInteraction(ctx, w, collectiveID, ar, callerID, req)
	case "consultancy":
		s.handleConsultancyInteraction(ctx, w, collectiveID, ar, callerID, req)
	default:
		// The FR31 gate (ADR-0054) applies to partner-owned agents only.
		if !test && needsOwnerApproval(ar.Agent) {
			s.parkForApproval(ctx, w, collectiveID, ar, callerID, req)
			return
		}
		run := s.runAgent(ctx, agentRun{
			CollectiveID: collectiveID, CollectiveSlug: collectiveSlug, CallerID: callerID,
			Agent: ar.Agent, Req: req,
		})
		result, invocationStatus, reason := run.Result, run.Status, run.Reason
		safeguards, llmResp := run.Safeguards, run.Usage

		recordCtx, done := recordContext(ctx)
		defer done()
		interactionID, err := s.emitOutbox(recordCtx, collectiveID, "interaction.executed", ar.Agent, callerID, req, result, invocationStatus, safeguards, llmResp)
		if err != nil {
			s.logger.Error("outbox emit failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "outbox write failed"})
			return
		}
		httpx.RespondJSON(w, http.StatusOK, apitypes.InteractResponse{
			Status:          invocationStatus,
			Reason:          reason,
			InteractionID:   interactionID,
			EngagementLevel: req.EngagementLevel,
			AgentName:       ar.Agent.Name,
			OwnerPartner:    ar.Agent.OwnerPartner,
			OwnerUsername:   ar.Agent.OwnerUsername,
			Result:          result,
			Safeguards:      safeguards,
		})
	}
}

// reasonCollectiveRuns refuses a question or a new review on an agent the
// collective owns.
const reasonCollectiveRuns = "the collective runs this agent, so it takes no questions or reviews; you can still ask the agent"

// needsOwner reports whether req goes to the agent's owner and the agent has
// none because the collective owns it (ADR-0094). A turn on a review that is
// already open carries a thread_id and goes to the thread's parties, so it
// passes.
func needsOwner(agent registryAgent, req apitypes.InteractRequest) bool {
	if agent.OwnerScope != "collective" {
		return false
	}
	switch req.EngagementLevel {
	case "question":
		return true
	case "review":
		var p struct {
			ThreadID string `json:"thread_id"`
		}
		return json.Unmarshal(req.Payload, &p) != nil || p.ThreadID == ""
	}
	return false
}

// emitAgent adapts a registryAgent to outboxemit.Agent — the two emit
// methods below are thin adapters over internal/outboxemit (ADR-0176 Tier 0):
// the emission mechanics (payload shape, marshal, insert, logging) live
// there; this file only maps the gateway's own domain types onto the
// package's duck-typed ones.
func emitAgent(agent registryAgent) outboxemit.Agent {
	return outboxemit.Agent{ID: agent.ID, Name: agent.Name, OwnerPartner: agent.OwnerPartner, OwnerScope: agent.OwnerScope}
}

func emitUsage(usage *LLMResponse) *outboxemit.Usage {
	if usage == nil {
		return nil
	}
	var calls []outboxemit.Usage
	for i := range usage.Calls {
		calls = append(calls, *emitUsage(&usage.Calls[i]))
	}
	return &outboxemit.Usage{
		Calls:     calls,
		Vendor:    usage.Vendor,
		Model:     usage.Model,
		KeySource: usage.KeySource,
		Tokens: outboxemit.TokenUsage{
			Input:      usage.Tokens.Input,
			CacheWrite: usage.Tokens.CacheWrite,
			CacheRead:  usage.Tokens.CacheRead,
			Output:     usage.Tokens.Output,
		},
		RoutedSkillID:        usage.RoutedSkillID,
		RoutingEvalID:        usage.RoutingEvalID,
		RoutingDial:          usage.RoutingDial,
		CounterfactualVendor: usage.CounterfactualVendor,
		CounterfactualModel:  usage.CounterfactualModel,
	}
}

func (s *server) emitOutbox(
	ctx context.Context,
	collectiveID string,
	eventType string,
	agent registryAgent,
	callerID string,
	req apitypes.InteractRequest,
	response json.RawMessage,
	status string,
	safeguards *apitypes.Safeguards,
	usage *LLMResponse,
) (string, error) {
	e := s.emitter(ctx)
	var sg any
	if safeguards != nil {
		sg = safeguards
	}
	return e.EmitOutbox(ctx, collectiveID, eventType, emitAgent(agent), callerID, req.EngagementLevel, req.Payload, response, status, sg, emitUsage(usage))
}

// emitLLMUsage records one LLM spend row to the ledger via a dedicated llm.usage
// outbox event (ADR-0117 §4), paired with the interaction.executed event it
// rides alongside (interaction_id links them). Best-effort: a metering miss must
// never fail the interaction, so errors are logged, not propagated.
func (s *server) emitLLMUsage(ctx context.Context, collectiveID, interactionID string, agent registryAgent, callerID, occurredAt string, usage *LLMResponse) {
	e := s.emitter(ctx)
	e.EmitLLMUsage(ctx, collectiveID, interactionID, emitAgent(agent), callerID, occurredAt, emitUsage(usage))
}

// emitter writes the events of the request ctx belongs to.
func (s *server) emitter(ctx context.Context) *outboxemit.Emitter {
	return &outboxemit.Emitter{Outbox: s.outbox, Logger: s.logger, Counterfactual: s.counterfactualEstimate, TestPayer: testRunPayer(ctx), EvalRunID: testRunID(ctx), Recorded: testRunRecorded(ctx)}
}

// attributedOwner is the owner_partner stamped on the interaction / usage row.
// For a partner-owned agent it is the agent's owner (today's model). For a
// collective-owned agent (ADR-0094) there is no partner owner, so cost follows
// the CALLER (the Decided rule, 2026-06-07): the calling partner is stamped,
// keeping the denormalised owner_partner NOT NULL and the per-(user,agent)
// usage projection meaningful without a sentinel id. Pure — unit-tested.
func attributedOwner(agent registryAgent, callerID string) string {
	return outboxemit.AttributedOwner(emitAgent(agent), callerID)
}

// logInboundEvent archives one VERIFIED inbound payload. Best-effort: a log
// failure is a warning, never a dispatch blocker.
func (s *server) logInboundEvent(ctx context.Context, collectiveID, adapterType, deliveryID string, payload []byte) {
	if s.inboundLog == nil {
		return
	}
	if err := s.inboundLog.Record(ctx, collectiveID, adapterType, deliveryID, payload); err != nil {
		s.logger.Warn("inbound event log failed", "err", err, "adapter", adapterType)
	}
}

// newHTTPServer is the gateway as it is served: its timeouts and the wrappers
// every request goes through.
func newHTTPServer(addr string, logger *slog.Logger, h http.Handler) *http.Server {
	return &http.Server{
		Addr:         addr,
		Handler:      withRequestLogging(logger, withRunDeadlines(h)),
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	}
}

func withRequestLogging(logger *slog.Logger, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: 200}
		h.ServeHTTP(sw, r)
		logger.Info("request", "method", r.Method, "path", r.URL.Path, "status", sw.status, "dur_ms", time.Since(start).Milliseconds())
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

// The logging wrapper must stay transparent to streaming (ADR-0141): the SSE
// handlers type-assert http.Flusher and reach the connection via Unwrap. These
// guards fail the build if either is ever dropped.
var (
	_ http.Flusher                              = (*statusWriter)(nil)
	_ interface{ Unwrap() http.ResponseWriter } = (*statusWriter)(nil)
)

func (s *statusWriter) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// Flush forwards to the wrapped writer so SSE handlers can flush each event
// through the logging middleware (ADR-0141). Without this the wrapper hides the
// underlying http.Flusher and a streamed response never reaches the client.
func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap exposes the underlying writer to http.NewResponseController, so an SSE
// handler can clear the server WriteTimeout via SetWriteDeadline through this
// wrapper (the same Unwrap contract a deadline-setting handler relies on).
func (s *statusWriter) Unwrap() http.ResponseWriter {
	return s.ResponseWriter
}

func getenv(k, def string) string {
	return env.Get(k, def)
}

// parseIssuerURLs reads OIDC_ISSUER_URLS (comma-separated, ADR-0104) and
// falls back to the single OIDC_ISSUER_URL for backward compatibility.
func parseIssuerURLs() []string {
	if v := os.Getenv("OIDC_ISSUER_URLS"); v != "" {
		parts := strings.Split(v, ",")
		for i, p := range parts {
			parts[i] = strings.TrimSpace(p)
		}
		return parts
	}
	return []string{getenv("OIDC_ISSUER_URL", "http://localhost:8080/realms/c0")}
}

// newDeliveryRegistry holds one factory per adapter slug; each delivery binds to
// its route's own integration creds (ADR-0122). New transports register here —
// never a switch.
func newDeliveryRegistry() *channels.Registry {
	r := channels.NewRegistry()
	r.Register("email", func(creds map[string]string) channels.ChannelAdapter {
		return channels.NewEmailAdapterFromCreds(creds, outbound.DialContext)
	})
	r.Register("slack", func(creds map[string]string) channels.ChannelAdapter {
		return channels.NewSlackAdapterFromCreds(creds, outbound.Client(10*time.Second))
	})
	return r
}
