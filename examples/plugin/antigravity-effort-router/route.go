package main

import (
	"encoding/json"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func routeModel(req pluginapi.ModelRouteRequest) pluginapi.ModelRouteResponse {
	if req.SourceFormat != "openai-response" {
		return pluginapi.ModelRouteResponse{}
	}
	switch req.RequestedModel {
	case "gemini-4-neon", "gemini-4-hydrogen":
	default:
		return pluginapi.ModelRouteResponse{}
	}

	var payload struct {
		Reasoning struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
	}
	if err := json.Unmarshal(req.Body, &payload); err != nil {
		return pluginapi.ModelRouteResponse{}
	}
	switch payload.Reasoning.Effort {
	case "low", "medium", "high", "xhigh":
		return pluginapi.ModelRouteResponse{
			Handled:     true,
			TargetKind:  pluginapi.ModelRouteTargetProvider,
			Target:      "antigravity",
			TargetModel: req.RequestedModel + "-" + payload.Reasoning.Effort,
			Reason:      "antigravity_reasoning_effort",
		}
	default:
		return pluginapi.ModelRouteResponse{}
	}
}
