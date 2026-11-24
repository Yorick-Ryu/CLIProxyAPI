package main

/*
#include <stdint.h>
#include <stdlib.h>

typedef struct {
    void *ptr;
    size_t len;
} cliproxy_buffer;

typedef struct {
    uint32_t abi_version;
    void *host_ctx;
    int (*call)(void *, const char *, const uint8_t *, size_t, cliproxy_buffer *);
    void (*free_buffer)(void *, size_t);
} cliproxy_host_api;

typedef struct {
    uint32_t abi_version;
    int (*call)(char *, uint8_t *, size_t, cliproxy_buffer *);
    void (*free_buffer)(void *, size_t);
    void (*shutdown)(void);
} cliproxy_plugin_api;

extern int cliproxyPluginCall(char *, uint8_t *, size_t, cliproxy_buffer *);
extern void cliproxyPluginFree(void *, size_t);

static void init_router(cliproxy_plugin_api *plugin, uint32_t version) {
    plugin->abi_version = version;
    plugin->call = cliproxyPluginCall;
    plugin->free_buffer = cliproxyPluginFree;
    plugin->shutdown = NULL;
}
*/
import "C"

import (
	"encoding/json"
	"unsafe"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

const pluginID = "antigravity-effort-router"

func main() {}

//export cliproxy_plugin_init
func cliproxy_plugin_init(_ *C.cliproxy_host_api, plugin *C.cliproxy_plugin_api) C.int {
	if plugin == nil {
		return 1
	}
	C.init_router(plugin, C.uint32_t(pluginabi.ABIVersion))
	return 0
}

//export cliproxyPluginCall
func cliproxyPluginCall(method *C.char, request *C.uint8_t, size C.size_t, response *C.cliproxy_buffer) C.int {
	if response == nil {
		return 1
	}
	response.ptr, response.len = nil, 0
	msg := struct {
		OK     bool `json:"ok"`
		Result any  `json:"result"`
	}{OK: true}
	switch C.GoString(method) {
	case pluginabi.MethodPluginRegister, pluginabi.MethodPluginReconfigure:
		msg.Result = struct {
			SchemaVersion uint32             `json:"schema_version"`
			Metadata      pluginapi.Metadata `json:"metadata"`
			Capabilities  map[string]bool    `json:"capabilities"`
		}{
			SchemaVersion: pluginabi.SchemaVersion,
			Metadata: pluginapi.Metadata{
				Name:             pluginID,
				Version:          "0.1.3",
				Author:           "BeiAPI",
				GitHubRepository: "https://github.com/Yorick-Ryu/CLIProxyAPI",
			},
			Capabilities: map[string]bool{"model_router": true},
		}
	case pluginabi.MethodModelRoute:
		var req pluginapi.ModelRouteRequest
		if err := json.Unmarshal(unsafe.Slice((*byte)(unsafe.Pointer(request)), int(size)), &req); err != nil {
			return 1
		}
		msg.Result = routeModel(req)
	case pluginabi.MethodPluginQuiesce, pluginabi.MethodPluginShutdown:
		msg.Result = struct{}{}
	default:
		return 1
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		return 1
	}
	response.ptr = C.CBytes(raw)
	response.len = C.size_t(len(raw))
	return 0
}

//export cliproxyPluginFree
func cliproxyPluginFree(ptr unsafe.Pointer, _ C.size_t) {
	C.free(ptr)
}
