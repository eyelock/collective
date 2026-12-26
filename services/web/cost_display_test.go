package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Every call behind these figures ran on a model with no price.
const (
	distUnpricedJSON = `{"method":"usage_proportional","currency":"USD","total_interactions":2,"total_cost":0,"total_true_cost":0,"unpriced_calls":5,"partners":[{"partner_id":"` + tPartner + `","username":"alice","interactions":2,"cost":0,"true_cost":0,"unpriced_calls":5}]}`
	costUnpricedJSON = `{"currency":"USD","total_calls":5,"total_cost":0,"by_vendor_model":[{"vendor":"openai","model":"llama3.1:8b","calls":5,"cost":0,"currency":"USD","unpriced_calls":5}]}`
)

func TestCosts_unpricedReadsNoPriceSet(t *testing.T) {
	meter := newFake().
		on(http.MethodGet, "/v1/usage/distribution", http.StatusOK, distUnpricedJSON).
		on(http.MethodGet, "/v1/usage/cost", http.StatusOK, costUnpricedJSON)
	s := newTestServer(t, newFake(), nil, meter)
	rec := httptest.NewRecorder()
	s.handleCosts(rec, adminCtxReq(http.MethodGet, "/costs", "", nil))
	body := rec.Body.String()

	// Collective 2, yours 2, per-Partner row and total 4, true-cost card, row and total 3.
	if got := strings.Count(body, "no price set"); got != 11 {
		t.Errorf("%d figures read \"no price set\", want 11", got)
	}
	if strings.Contains(body, "0.0000") {
		t.Error("an unpriced figure reads as zero cost")
	}

	_, amount, _, noPrice, has := s.gatherMyCost(ctxReq(http.MethodGet, "/me", "", nil), testSession())
	if !has || !noPrice || amount != 0 {
		t.Errorf("gatherMyCost: amount %v noPrice %v has %v", amount, noPrice, has)
	}
}

// Priced spend beside unpriced calls keeps its figure and says what it leaves out.
func TestCosts_partlyPricedSaysWhatIsLeftOut(t *testing.T) {
	meter := newFake().on(http.MethodGet, "/v1/usage/distribution", http.StatusOK,
		`{"currency":"USD","total_cost":0.07,"total_true_cost":0.07,"unpriced_calls":3,"partners":[]}`)
	s := newTestServer(t, nil, nil, meter)
	rec := httptest.NewRecorder()
	s.handleCosts(rec, ctxReq(http.MethodGet, "/costs", "", nil))
	body := rec.Body.String()

	for _, want := range []string{"0.0700 USD", "Calls on a model with no price, not counted here: 3."} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(body, "no price set") {
		t.Error("a priced figure must not read \"no price set\"")
	}
}

func TestModelRateCard_unpricedReadsNoPriceSet(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/llm/models", http.StatusOK,
		`{"models":[{"id":"m1","vendor":"openai","model":"llama3.1:8b","display_name":"Local Llama","context_window":8000,"input_per_mtok":0,"output_per_mtok":0,"cache_read_per_mtok":0,"priced":false}]}`)
	s := newTestServer(t, fullAdminReg(), gw, nil)
	rec := httptest.NewRecorder()
	s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin", "", nil))
	body := rec.Body.String()

	if !strings.Contains(body, "Local Llama") || !strings.Contains(body, ">no price set</td>") {
		t.Error("the rate card must show the unpriced model as \"no price set\"")
	}
	if strings.Contains(body, "$0.00") {
		t.Error("an unpriced model reads as free")
	}
}

// An empty rate field is not sent: the gateway tells no price from a price of 0.
func TestHandleCreateLLMModelWeb_emptyRatesAreLeftOut(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/llm/models", http.StatusOK, `{"status":"ok"}`)
	s := newTestServer(t, nil, gw, nil)
	s.handleCreateLLMModel(httptest.NewRecorder(), ctxReq(http.MethodPost, "/x",
		"vendor=openai&model=llama3.1%3A8b&display_name=Local&context_window=8000&input_per_mtok=&output_per_mtok=&cache_write_per_mtok=&cache_read_per_mtok=", nil))

	c := gw.lastTo(http.MethodPost, "/v1/llm/models")
	if c == nil {
		t.Fatal("expected a gateway call")
	}
	var body map[string]any
	_ = json.Unmarshal(c.body, &body)
	for _, name := range []string{"input_per_mtok", "output_per_mtok", "cache_write_per_mtok", "cache_read_per_mtok"} {
		if v, sent := body[name]; sent {
			t.Errorf("%s sent as %v", name, v)
		}
	}
}
