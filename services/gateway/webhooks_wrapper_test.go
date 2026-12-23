// webhooks_wrapper_test.go — unit coverage for webhooks_wrapper.go's
// composition-root glue: webhooksDeps() wiring, the two adapter methods
// (webhooksIntegrationsAdapter.ListCredentialsForKindSpine,
// webhooksEventLogAdapter.LogInboundEvent), and the NewDiscussionWriter/
// NewTaskWriter factory closures.
package main

import (
	"context"
	"errors"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/inbound"
	"github.com/eyelock/collective/services/gateway/internal/integrations"
)

func TestWebhooksDeps_Wiring(t *testing.T) {
	pi := &fakePartnerIntegrationStore{}
	srv := &server{
		logger:              discardLogger(),
		collectives:         happyResolver(),
		partnerIntegrations: pi,
		echos:               &fakeEchoStore{},
	}
	deps := srv.webhooksDeps()

	if deps.Logger == nil {
		t.Error("Deps.Logger must be wired")
	}
	if deps.Collectives == nil {
		t.Error("Deps.Collectives must be wired")
	}
	if deps.Echos == nil {
		t.Error("Deps.Echos must be wired")
	}
	if _, ok := deps.IntegrationCreds.(webhooksIntegrationsAdapter); !ok {
		t.Errorf("Deps.IntegrationCreds = %T, want webhooksIntegrationsAdapter", deps.IntegrationCreds)
	}
	if _, ok := deps.EventLog.(webhooksEventLogAdapter); !ok {
		t.Errorf("Deps.EventLog = %T, want webhooksEventLogAdapter", deps.EventLog)
	}
	if deps.NewDiscussionWriter == nil {
		t.Fatal("Deps.NewDiscussionWriter must be wired")
	}
	if deps.NewTaskWriter == nil {
		t.Fatal("Deps.NewTaskWriter must be wired")
	}

	// The factory closures must construct the exact original wrapper
	// literals, live *server included — not detached copies.
	dw := deps.NewDiscussionWriter("c1", "slack", inbound.Via{})
	dsw, ok := dw.(*discussionSpineWriter)
	if !ok {
		t.Fatalf("NewDiscussionWriter() = %T, want *discussionSpineWriter", dw)
	}
	if dsw.srv != srv || dsw.collectiveID != "c1" || dsw.channelType != "slack" {
		t.Errorf("discussionSpineWriter = %+v, want srv=%p collectiveID=c1 channelType=slack", dsw, srv)
	}

	tw := deps.NewTaskWriter("c1", "github-issues", inbound.Via{})
	tsw, ok := tw.(*taskSpineWriter)
	if !ok {
		t.Fatalf("NewTaskWriter() = %T, want *taskSpineWriter", tw)
	}
	if tsw.srv != srv || tsw.collectiveID != "c1" {
		t.Errorf("taskSpineWriter = %+v, want srv=%p collectiveID=c1", tsw, srv)
	}
}

func TestWebhooksIntegrationsAdapter_ListCredentialsForKindSpine(t *testing.T) {
	pi := &fakePartnerIntegrationStore{
		adapterCreds: []integrations.IntegrationCreds{
			{ID: "i1", Creds: map[string]string{"webhook_secret": "s1"}},
			{ID: "i2", Creds: map[string]string{"webhook_secret": "s2"}},
		},
	}
	a := webhooksIntegrationsAdapter{store: pi}
	out, err := a.ListCredentialsForKindSpine(context.Background(), "c1", "github", "tasks")
	if err != nil {
		t.Fatalf("ListCredentialsForKindSpine() err = %v", err)
	}
	if len(out) != 2 || out[0].Creds["webhook_secret"] != "s1" || out[1].Creds["webhook_secret"] != "s2" {
		t.Errorf("out = %+v, want the two rows' Creds narrowed onto InstanceCreds", out)
	}
}

func TestWebhooksIntegrationsAdapter_ListCredentialsForKindSpine_Error(t *testing.T) {
	pi := &fakePartnerIntegrationStore{adapterCredsErr: errors.New("db down")}
	a := webhooksIntegrationsAdapter{store: pi}
	out, err := a.ListCredentialsForKindSpine(context.Background(), "c1", "github", "tasks")
	if err == nil {
		t.Fatal("ListCredentialsForKindSpine() err = nil, want the store's error propagated")
	}
	if out != nil {
		t.Errorf("out = %+v, want nil on error", out)
	}
}

func TestWebhooksEventLogAdapter_LogInboundEvent(t *testing.T) {
	// logInboundEvent (main.go) is E2E-covered SQL; this test only proves the
	// adapter forwards to it rather than duplicating that logic — a nil pool
	// mid-insert is enough to observe the call happened without panicking
	// before it (logInboundEvent itself guards a nil outbox/logger setup).
	srv := &server{logger: discardLogger()}
	a := webhooksEventLogAdapter{srv: srv}
	// Must not panic: forwards straight through to srv.logInboundEvent.
	a.LogInboundEvent(context.Background(), "c1", "github-issues", "delivery-1", []byte(`{}`))
}
