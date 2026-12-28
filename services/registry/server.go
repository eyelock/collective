package main

import (
	"crypto/ed25519"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/skills"
)

// serverConfig holds the non-pool dependencies passed to newServer. Everything
// that is purely derived from the pool (stores, resolvers) is wired inside
// newServer itself — callers only provide what can't be inferred from the pool.
type serverConfig struct {
	collectives      collectiveResolver
	callTokens       callTokenVerifier
	keyStore         skills.KeyStore
	signingKey       ed25519.PrivateKey
	signingPublicKey ed25519.PublicKey
	publicBaseURL    string
	githubAPIBase    string
}

// newServer constructs a server with all pool-backed stores wired from pool.
func newServer(logger *slog.Logger, pool *pgxpool.Pool, cfg serverConfig) *server {
	srv := &server{
		logger:            logger,
		db:                pool,
		collectives:       cfg.collectives,
		rbac:              pgxRBACStore{pool: pool},
		workspaces:        pgxWorkspaceStore{pool: pool},
		templates:         pgxTemplateStore{pool: pool},
		acl:               pgxACLStore{pool: pool},
		channels:          pgxChannelStore{pool: pool},
		drafts:            pgxDraftStore{pool: pool},
		publications:      pgxPublicationStore{pool: pool},
		billing:           pgxBillingStore{pool: pool},
		network:           pgxNetworkStore{pool: pool},
		cards:             pgxCardStore{pool: pool},
		profiles:          pgxProfileStore{pool: pool},
		conciergeSettings: pgxConciergeSettingsStore{pool: pool},
		partnerDB:         pgxPartnerDB{pool: pool},
		messages:          pgxMessageStore{pool: pool},
		nominations:       pgxNominationStore{pool: pool},
		agentNominations:  pgxAgentNominationStore{pool: pool},
		invitations:       pgxInvitationStore{pool: pool},
		projects:          pgxProjectStore{pool: pool},
		forums:            pgxForumAdminStore{pool: pool},
		deletions:         pgxDeletionStore{pool: pool},
		consent:           pgxConsentStore{pool: pool},
		preferences:       pgxPreferenceStore{pool: pool},
		withdrawal:        pgxWithdrawalStore{pool: pool},
		tokens:            pgxTokenStore{pool: pool},
		plugins:           pgxPluginStore{pool: pool, keyStore: cfg.keyStore},
		skillVersions:     pgxSkillVersionStore{pool: pool, keyStore: cfg.keyStore},
		driftLister:       gogitRefLister{},
		candidateStager:   registryCandidateStager{store: pgxPluginStore{pool: pool, keyStore: cfg.keyStore}, keyStore: cfg.keyStore},
		marketplace:       pgxSkillMarketplaceStore{pool: pool, keyStore: cfg.keyStore},
		stores:            pgxStoreStore{pool: pool},
		parties:           pgxPartyResolver{pool: pool},
		visibility:        pgxVisibilityDB{pool: pool},
		callTokens:        cfg.callTokens,
		keyStore:          cfg.keyStore,
		signingKey:        cfg.signingKey,
		signingPublicKey:  cfg.signingPublicKey,
		publicBaseURL:     cfg.publicBaseURL,
		githubAPIBase:     cfg.githubAPIBase,
	}
	srv.txBegin = pool.Begin
	srv.partnerCollective = srv.resolveCollectiveForPartner
	return srv
}
