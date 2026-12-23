package main

import "testing"

func TestApplyPasswordEnv(t *testing.T) {
	sc := &Scenario{Partners: []PartnerCred{
		{Ref: "kai", Password: "dev"},
		{Ref: "noor", Password: "dev"},
	}}
	env := map[string]string{"DEMO_KAI_PASSWORD": "real-kai"}
	applyPasswordEnv(sc, func(k string) string { return env[k] })

	if sc.Partners[0].Password != "real-kai" {
		t.Fatalf("kai password not overridden from env: %q", sc.Partners[0].Password)
	}
	if sc.Partners[1].Password != "dev" {
		t.Fatalf("noor password should keep the scenario value (no env set): %q", sc.Partners[1].Password)
	}
}
