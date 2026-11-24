package main

import (
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestRouteModel(t *testing.T) {
	for _, model := range []string{"gemini-4-neon", "gemini-4-hydrogen", "gemini-4-carbon", "gemini-4-argon", "gemini-3.8-flash"} {
		efforts := []string{"low", "medium", "high"}
		if model == "gemini-4-neon" || model == "gemini-4-hydrogen" {
			efforts = append(efforts, "xhigh")
		}
		for _, effort := range efforts {
			got := routeModel(pluginapi.ModelRouteRequest{
				RequestedModel: model,
				SourceFormat:   "openai-response",
				Body:           []byte(`{"reasoning":{"effort":"` + effort + `","summary":"auto"}}`),
			})
			if !got.Handled || got.TargetKind != pluginapi.ModelRouteTargetProvider || got.Target != "antigravity" || got.TargetModel != model+"-"+effort {
				t.Errorf("%s %s: unexpected route %+v", model, effort, got)
			}
		}
	}
}

func TestRouteModelLeavesOtherRequestsAlone(t *testing.T) {
	for _, tc := range []struct{ model, format, body string }{
		{"gemini-4-neon-xhigh", "openai-response", `{"reasoning":{"effort":"low"}}`},
		{"gemini-4-carbon", "openai-response", `{"reasoning":{"effort":"xhigh"}}`},
		{"gemini-4-argon", "openai-response", `{"reasoning":{"effort":"xhigh"}}`},
		{"gemini-3.8-flash", "openai-response", `{"reasoning":{"effort":"xhigh"}}`},
		{"gemini-3.8-flash", "openai-response", `{}`},
		{"gemini-3.8-flash", "openai", `{"reasoning_effort":"low"}`},
		{"gemini-4-neon", "openai", `{"reasoning":{"effort":"low"}}`},
		{"gemini-4-neon", "openai-response", `{"reasoning":{"summary":"auto"}}`},
		{"gemini-4-neon", "openai-response", `{"reasoning":{"effort":"max"}}`},
		{"gemini-4-neon", "openai-response", `{"reasoning":`},
	} {
		got := routeModel(pluginapi.ModelRouteRequest{RequestedModel: tc.model, SourceFormat: tc.format, Body: []byte(tc.body)})
		if got.Handled {
			t.Errorf("%+v: unexpected route %+v", tc, got)
		}
	}
}
