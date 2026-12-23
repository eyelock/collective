// integrations_wrapper_test.go — unit coverage for integrations_wrapper.go's
// composition-root glue: the llmKeyValidatorAdapter that narrows *LLMClient
// to the KeyValidator interface internal/integrations' credential-probe path
// needs.
package main

import (
	"context"
	"strings"
	"testing"
)

func TestLLMKeyValidatorAdapter_ValidateKey_Forwards(t *testing.T) {
	// No provider registered for "no-such-vendor" and it isn't the anthropic
	// default, so LLMClient.provider() returns an error without any network
	// call — proving ValidateKey forwards to client.validateKey rather than
	// swallowing or short-circuiting.
	adapter := llmKeyValidatorAdapter{client: &LLMClient{}}

	err := adapter.ValidateKey(context.Background(), "no-such-vendor", "test-key")
	if err == nil {
		t.Fatal("ValidateKey() = nil, want error for unregistered vendor")
	}
	if !strings.Contains(err.Error(), "no-such-vendor") {
		t.Errorf("ValidateKey() error = %q, want it to mention the vendor", err.Error())
	}
}
