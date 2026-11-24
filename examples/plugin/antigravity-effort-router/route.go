package main

import (
	"encoding/json"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func routeModel(req pluginapi.ModelRouteRequest) pluginapi.ModelRouteResponse {
	if req.SourceFormat != "openai-response" {
		return pluginapi.ModelRouteResponse{}
	}
	allowsXHigh := false
	switch req.RequestedModel {
	case "gemini-4-neon", "gemini-4-hydrogen":
		allowsXHigh = true
	case "gemini-4-carbon", "gemini-4-argon", "gemini-3.8-flash":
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
	effort := payload.Reasoning.Effort
	switch effort {
	case "low", "medium", "high":
	case "xhigh":
		if !allowsXHigh {
			return pluginapi.ModelRouteResponse{}
		}
	default:
		return pluginapi.ModelRouteResponse{}
	}
	return pluginapi.ModelRouteResponse{
		Handled:     true,
		TargetKind:  pluginapi.ModelRouteTargetProvider,
		Target:      "antigravity",
		TargetModel: req.RequestedModel + "-" + effort,
		Reason:      "antigravity_reasoning_effort",
	}
}
