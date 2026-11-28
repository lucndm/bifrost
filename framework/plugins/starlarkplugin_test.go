package plugins

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/maximhq/bifrost/core/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func loadStarlark(t testing.TB, src string, config any) *StarlarkPlugin {
	t.Helper()
	p, err := NewStarlarkPluginLoader(nil).Load(StarlarkPluginConfig{Name: "test", Source: &src, Config: config})
	require.NoError(t, err)
	return p
}

func newChatRequest(content string) *schemas.BifrostRequest {
	return &schemas.BifrostRequest{
		RequestType: schemas.ChatCompletionRequest,
		ChatRequest: &schemas.BifrostChatRequest{
			Provider: schemas.OpenAI,
			Model:    "gpt-4o",
			Input: []schemas.ChatMessage{{
				Role:    schemas.ChatMessageRoleUser,
				Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr(content)},
			}},
			Params: &schemas.ChatParameters{Temperature: schemas.Ptr(0.5)},
		},
	}
}

func newTestContext() *schemas.BifrostContext {
	return schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
}

func TestStarlarkPreLLMHookEditsTheRequest(t *testing.T) {
	p := loadStarlark(t, `
def pre_llm_hook(ctx, req):
    req.model = req.model + "-mini"
    req.params.temperature = 0.1
    req.input.append({"role": "system", "content": "be brief"})
`, nil)
	req := newChatRequest("hello")
	got, sc, err := p.PreLLMHook(newTestContext(), req)
	require.NoError(t, err)
	require.Nil(t, sc)
	require.Same(t, req, got)
	assert.Equal(t, "gpt-4o-mini", req.ChatRequest.Model)
	assert.Equal(t, 0.1, *req.ChatRequest.Params.Temperature)
	require.Len(t, req.ChatRequest.Input, 2)
	assert.Equal(t, schemas.ChatMessageRoleSystem, req.ChatRequest.Input[1].Role)
	assert.Equal(t, "be brief", *req.ChatRequest.Input[1].Content.ContentStr)
}

func TestStarlarkFailedHookLeavesTheRequestUntouched(t *testing.T) {
	p := loadStarlark(t, `
def pre_llm_hook(ctx, req):
    req.model = "changed"
    req.params.temperature = 2.0
    req.input.append({"role": "system", "content": "x"})
    fail("boom")
`, nil)
	req := newChatRequest("hello")
	params := req.ChatRequest.Params
	_, sc, err := p.PreLLMHook(newTestContext(), req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boom")
	assert.Nil(t, sc)
	assert.Equal(t, "gpt-4o", req.ChatRequest.Model)
	assert.Same(t, params, req.ChatRequest.Params)
	assert.Equal(t, 0.5, *params.Temperature, "the shared params struct must not be written")
	assert.Len(t, req.ChatRequest.Input, 1)
}

func TestStarlarkEditsNeverWriteSharedContainers(t *testing.T) {
	p := loadStarlark(t, `
def pre_mcp_connection_hook(ctx, req):
    req.headers["X-Tenant"] = "acme"
    req.stdio_args.append("--verbose")
`, nil)
	shared := map[string]string{"Authorization": "Bearer configured"}
	args := make([]string, 1, 4) // spare capacity: an append in place would write the shared array
	args[0] = "serve"
	req := &schemas.BifrostMCPConnectRequest{ClientName: "c", Headers: shared, StdioArgs: args}
	_, _, err := p.PreMCPConnectionHook(newTestContext(), req)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"Authorization": "Bearer configured"}, shared, "the client configuration's header map was written")
	assert.Equal(t, "acme", req.Headers["X-Tenant"])
	assert.Equal(t, "Bearer configured", req.Headers["Authorization"])
	assert.Equal(t, []string{"serve", "--verbose"}, req.StdioArgs)
	assert.Equal(t, "", args[:2][1], "the configured argv's backing array was written")
}

func TestStarlarkShortCircuits(t *testing.T) {
	p := loadStarlark(t, `
def pre_llm_hook(ctx, req):
    if req.model == "blocked":
        return bifrost.short_circuit(error=bifrost.error("model not allowed", status=403, allow_fallbacks=False))
    return bifrost.short_circuit(response={
        "id": "cached-1",
        "object": "chat.completion",
        "model": req.model,
        "choices": [{"index": 0, "message": {"role": "assistant", "content": "from the script"}, "finish_reason": "stop"}],
    })
`, nil)
	req := newChatRequest("hi")
	_, sc, err := p.PreLLMHook(newTestContext(), req)
	require.NoError(t, err)
	require.NotNil(t, sc)
	require.NotNil(t, sc.Response)
	require.NotNil(t, sc.Response.ChatResponse)
	assert.Equal(t, "cached-1", sc.Response.ChatResponse.ID)
	require.Len(t, sc.Response.ChatResponse.Choices, 1)

	req.ChatRequest.Model = "blocked"
	_, sc, err = p.PreLLMHook(newTestContext(), req)
	require.NoError(t, err)
	require.NotNil(t, sc)
	require.NotNil(t, sc.Error)
	assert.Equal(t, 403, *sc.Error.StatusCode)
	assert.Equal(t, "model not allowed", sc.Error.Error.Message)
	assert.False(t, *sc.Error.AllowFallbacks)
}

func TestStarlarkPostLLMHookEditsAndInvalidates(t *testing.T) {
	p := loadStarlark(t, `
def post_llm_hook(ctx, resp, err):
    if resp == None:
        return
    if resp.model == "forbidden":
        return bifrost.invalidate(error=bifrost.error("filtered", status=451))
    resp.system_fingerprint = "edited"
`, nil)
	resp := &schemas.BifrostResponse{ChatResponse: &schemas.BifrostChatResponse{ID: "r", Model: "gpt-4o"}}
	gotResp, gotErr, err := p.PostLLMHook(newTestContext(), resp, nil)
	require.NoError(t, err)
	require.Nil(t, gotErr)
	assert.Equal(t, "edited", gotResp.ChatResponse.SystemFingerprint)

	resp.ChatResponse.Model = "forbidden"
	gotResp, gotErr, err = p.PostLLMHook(newTestContext(), resp, nil)
	require.NoError(t, err)
	assert.Nil(t, gotResp)
	require.NotNil(t, gotErr)
	assert.Equal(t, 451, *gotErr.StatusCode)

	upstream := &schemas.BifrostError{Error: &schemas.ErrorField{Message: "upstream"}}
	gotResp, gotErr, err = p.PostLLMHook(newTestContext(), nil, upstream)
	require.NoError(t, err)
	assert.Nil(t, gotResp)
	assert.Same(t, upstream, gotErr)
}

func TestStarlarkPostLLMHookRecovers(t *testing.T) {
	p := loadStarlark(t, `
def post_llm_hook(ctx, resp, err):
    if err != None:
        return bifrost.recover(response={"id": "fallback", "object": "chat.completion", "model": "local", "choices": []})
`, nil)
	upstream := &schemas.BifrostError{Error: &schemas.ErrorField{Message: "upstream"}, ExtraFields: schemas.BifrostErrorExtraFields{RequestType: schemas.ChatCompletionRequest}}
	gotResp, gotErr, err := p.PostLLMHook(newTestContext(), nil, upstream)
	require.NoError(t, err)
	assert.Nil(t, gotErr)
	require.NotNil(t, gotResp)
	assert.Equal(t, "fallback", gotResp.ChatResponse.ID)
}

func TestStarlarkHidesFieldsAndContextSecrets(t *testing.T) {
	p := loadStarlark(t, `
def pre_llm_hook(ctx, req):
    for name in ["raw_request_body", "custom_tool_names"]:
        if hasattr(req, name):
            fail("exposed " + name)
    if hasattr(req.params, "extra_params"):
        fail("exposed extra_params")
    for name in dir(ctx):
        if name in ["virtual_key", "api_key", "selected_key"]:
            fail("ctx exposed " + name)
    if ctx.virtual_key_id != "vk-1":
        fail("virtual key id missing")
`, nil)
	ctx := newTestContext()
	ctx.SetValue(schemas.BifrostContextKeyVirtualKey, "sk-bf-secret")
	ctx.SetValue(schemas.BifrostContextKeyGovernanceVirtualKeyID, "vk-1")
	req := newChatRequest("hi")
	req.ChatRequest.RawRequestBody = []byte(`{"secret":true}`)
	_, _, err := p.PreLLMHook(ctx, req)
	require.NoError(t, err)
}

func TestStarlarkDeclaresOnlyTheHooksItDefines(t *testing.T) {
	p := loadStarlark(t, `
def pre_llm_hook(ctx, req):
    req.model = "x"

def post_llm_hook(ctx, resp, err):
    pass

def http_pre_hook(ctx, req):
    return None

def pre_mcp_hook(ctx, req):
    """Does nothing."""
    return req
`, nil)
	assert.True(t, p.DeclaresPluginType(schemas.PluginTypeLLM))
	assert.False(t, p.DeclaresPluginType(schemas.PluginTypeHTTP), "a hook that only returns None is never called")
	assert.False(t, p.DeclaresPluginType(schemas.PluginTypeMCP), "a hook that returns its argument is never called")
	assert.False(t, p.DeclaresPluginType(schemas.PluginTypeObservability))
	assert.Equal(t, []string{"pre_llm_hook"}, p.Hooks())
	_, ok := schemas.AsHTTPTransportPlugin(p)
	assert.False(t, ok)
	_, ok = schemas.AsLLMPlugin(p)
	assert.True(t, ok)
}

func TestStarlarkMatchSkipsTheInterpreter(t *testing.T) {
	p := loadStarlark(t, `
MATCH = {"providers": ["anthropic"], "models": ["claude-*"], "streaming": False}

def pre_llm_hook(ctx, req):
    fail("ran for " + req.model)
`, nil)
	_, _, err := p.PreLLMHook(newTestContext(), newChatRequest("hi"))
	require.NoError(t, err, "a request outside MATCH must not run the hook")

	req := newChatRequest("hi")
	req.ChatRequest.Provider = schemas.Anthropic
	req.ChatRequest.Model = "claude-sonnet"
	_, _, err = p.PreLLMHook(newTestContext(), req)
	require.ErrorContains(t, err, "ran for claude-sonnet")

	req.RequestType = schemas.ChatCompletionStreamRequest
	_, _, err = p.PreLLMHook(newTestContext(), req)
	require.NoError(t, err, "streaming: False must skip a stream request")
}

func TestStarlarkMatchPerHookAndUnknownKeys(t *testing.T) {
	p := loadStarlark(t, `
MATCH = {"http_pre_hook": {"paths": ["/v1/chat"]}}

def http_pre_hook(ctx, req):
    req.set_header("X-Seen", "1")
`, nil)
	req := &schemas.HTTPRequest{Path: "/v1/embeddings", Headers: map[string]string{}}
	_, err := p.HTTPTransportPreHook(newTestContext(), req)
	require.NoError(t, err)
	assert.Empty(t, req.Headers)
	req.Path = "/v1/chat/completions"
	_, err = p.HTTPTransportPreHook(newTestContext(), req)
	require.NoError(t, err)
	assert.Equal(t, "1", req.Headers["X-Seen"])

	src := "MATCH = {\"colours\": [\"red\"]}\ndef pre_llm_hook(ctx, req):\n    req.model = 'x'\n"
	_, err = NewStarlarkPluginLoader(nil).Load(StarlarkPluginConfig{Name: "bad", Source: &src})
	require.ErrorContains(t, err, `unknown key "colours"`)
}

func TestStarlarkLimitsStopARunawayHook(t *testing.T) {
	src := `
def pre_llm_hook(ctx, req):
    if req.model == "spin":
        while True:
            pass
    req.model = "ok"
`
	p, err := NewStarlarkPluginLoader(nil).Load(StarlarkPluginConfig{Name: "spin", Source: &src, Limits: &schemas.StarlarkPluginLimits{MaxSteps: 10_000}})
	require.NoError(t, err)
	req := newChatRequest("hi")
	req.ChatRequest.Model = "spin"
	_, _, err = p.PreLLMHook(newTestContext(), req)
	require.ErrorContains(t, err, "too many steps")
	assert.Equal(t, "spin", req.ChatRequest.Model)
	// The next call gets a fresh budget on a thread that did not hit a limit.
	req.ChatRequest.Model = "fine"
	_, _, err = p.PreLLMHook(newTestContext(), req)
	require.NoError(t, err)
	assert.Equal(t, "ok", req.ChatRequest.Model)
}

func TestStarlarkRejectsRecursionAndStashingState(t *testing.T) {
	p := loadStarlark(t, `
SEEN = []

def walk(n):
    return walk(n + 1)

def pre_llm_hook(ctx, req):
    if req.model == "recurse":
        walk(0)
    SEEN.append(req.model)
`, nil)
	req := newChatRequest("hi")
	req.ChatRequest.Model = "recurse"
	_, _, err := p.PreLLMHook(newTestContext(), req)
	require.ErrorContains(t, err, "called recursively")
	req.ChatRequest.Model = "secret"
	_, _, err = p.PreLLMHook(newTestContext(), req)
	require.ErrorContains(t, err, "frozen", "request data must not survive into module state")
}

func TestStarlarkHTTPHooks(t *testing.T) {
	p := loadStarlark(t, `
def http_pre_hook(ctx, req):
    if req.header("x-block") == "yes":
        return bifrost.http_response(status=429, body={"error": "slow down"}, headers={"Retry-After": "1"})
    req.set_header("X-Plugin", "starlark")
    req.delete_header("x-remove")
    if req.json_get("model") == "gpt-4o":
        req.json_set("model", "gpt-4o-mini")
        req.json_delete("user")

def http_post_hook(ctx, req, resp):
    resp.headers["X-Status"] = str(resp.status_code)
`, nil)
	body := []byte(`{"model":"gpt-4o","user":"u1","messages":[]}`)
	req := &schemas.HTTPRequest{Path: "/v1/chat/completions", Headers: map[string]string{"X-Remove": "1"}, Body: body}
	resp, err := p.HTTPTransportPreHook(newTestContext(), req)
	require.NoError(t, err)
	assert.Nil(t, resp)
	assert.Equal(t, map[string]string{"X-Plugin": "starlark"}, req.Headers)
	assert.JSONEq(t, `{"model":"gpt-4o-mini","messages":[]}`, string(req.Body))
	assert.JSONEq(t, `{"model":"gpt-4o","user":"u1","messages":[]}`, string(body), "the original body buffer was written")

	req.Headers = map[string]string{"X-Block": "yes"}
	resp, err = p.HTTPTransportPreHook(newTestContext(), req)
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, 429, resp.StatusCode)
	assert.Equal(t, "1", resp.Headers["Retry-After"])
	assert.JSONEq(t, `{"error":"slow down"}`, string(resp.Body))

	httpResp := &schemas.HTTPResponse{StatusCode: 200, Headers: map[string]string{}}
	require.NoError(t, p.HTTPTransportPostHook(newTestContext(), req, httpResp))
	assert.Equal(t, "200", httpResp.Headers["X-Status"])
}

func TestStarlarkStreamChunkHookNeverEndsTheStream(t *testing.T) {
	p := loadStarlark(t, `
def http_stream_chunk_hook(ctx, req, chunk):
    if chunk.id == "drop":
        return bifrost.skip()
    if chunk.id == "broken":
        fail("bad chunk")
    chunk.model = "rewritten"
`, nil)
	req := &schemas.HTTPRequest{Path: "/v1/chat/completions"}
	chunk := &schemas.BifrostStreamChunk{BifrostChatResponse: &schemas.BifrostChatResponse{ID: "c1", Model: "gpt-4o"}}
	got, err := p.HTTPTransportStreamChunkHook(newTestContext(), req, chunk)
	require.NoError(t, err)
	assert.Equal(t, "rewritten", got.BifrostChatResponse.Model)

	chunk.BifrostChatResponse.ID = "drop"
	got, err = p.HTTPTransportStreamChunkHook(newTestContext(), req, chunk)
	require.NoError(t, err)
	assert.Nil(t, got)

	chunk.BifrostChatResponse.ID = "broken"
	got, err = p.HTTPTransportStreamChunkHook(newTestContext(), req, chunk)
	require.Error(t, err)
	assert.Same(t, chunk, got, "a failing script must hand the chunk back, or the stream ends")
}

func TestStarlarkContextCarriesPluginStateBetweenHooks(t *testing.T) {
	p := loadStarlark(t, `
def pre_llm_hook(ctx, req):
    ctx.set("original_model", req.model)
    req.model = "routed"

def post_llm_hook(ctx, resp, err):
    resp.system_fingerprint = ctx.get("original_model", "unset")
`, nil)
	ctx := newTestContext()
	_, _, err := p.PreLLMHook(ctx, newChatRequest("hi"))
	require.NoError(t, err)
	resp := &schemas.BifrostResponse{ChatResponse: &schemas.BifrostChatResponse{}}
	_, _, err = p.PostLLMHook(ctx, resp, nil)
	require.NoError(t, err)
	assert.Equal(t, "gpt-4o", resp.ChatResponse.SystemFingerprint)
	_, ok := ctx.Value("original_model").(string)
	assert.False(t, ok, "a script key must not land in Bifrost's own key space")
}

func TestStarlarkConfigInitAndCleanup(t *testing.T) {
	p := loadStarlark(t, `
LIMITS = {}

def init(config):
    LIMITS["max"] = config["max_tokens"]

def pre_llm_hook(ctx, req):
    req.params.max_completion_tokens = LIMITS["max"]

def cleanup():
    pass
`, map[string]any{"max_tokens": float64(256)})
	req := newChatRequest("hi")
	_, _, err := p.PreLLMHook(newTestContext(), req)
	require.NoError(t, err)
	require.NotNil(t, req.ChatRequest.Params.MaxCompletionTokens)
	assert.Equal(t, 256, *req.ChatRequest.Params.MaxCompletionTokens)
	require.NoError(t, p.Cleanup())
	require.NoError(t, p.Cleanup())
}

func TestStarlarkInjectReceivesTheTrace(t *testing.T) {
	p := loadStarlark(t, `
def inject(trace):
    if trace["RequestID"] != "req-1":
        fail("wrong trace: " + str(trace["RequestID"]))
`, nil)
	assert.True(t, p.DeclaresPluginType(schemas.PluginTypeObservability))
	require.NoError(t, p.Inject(context.Background(), &schemas.Trace{RequestID: "req-1"}))
	require.ErrorContains(t, p.Inject(context.Background(), &schemas.Trace{RequestID: "other"}), "wrong trace")
}

func TestStarlarkConcurrentCallsShareNothing(t *testing.T) {
	p := loadStarlark(t, `
def pre_llm_hook(ctx, req):
    req.model = req.model + "-" + ctx.request_id
`, nil)
	var wg sync.WaitGroup
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				ctx := newTestContext()
				id := fmt.Sprintf("%d-%d", g, i)
				ctx.SetValue(schemas.BifrostContextKeyRequestID, id)
				req := newChatRequest("hi")
				if _, _, err := p.PreLLMHook(ctx, req); err != nil {
					t.Error(err)
					return
				}
				if want := "gpt-4o-" + id; req.ChatRequest.Model != want {
					t.Errorf("model = %q, want %q", req.ChatRequest.Model, want)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestStarlarkMessagesAreReadOnlyDicts(t *testing.T) {
	p := loadStarlark(t, `
def pre_llm_hook(ctx, req):
    first = req.input[0]
    if first["content"] != "hello":
        fail("content " + str(first["content"]))
    if req.model == "mutate":
        first["content"] = "changed"
    req.input[0] = {"role": "user", "content": first["content"].upper()}
`, nil)
	req := newChatRequest("hello")
	_, _, err := p.PreLLMHook(newTestContext(), req)
	require.NoError(t, err)
	assert.Equal(t, "HELLO", *req.ChatRequest.Input[0].Content.ContentStr)

	req = newChatRequest("hello")
	req.ChatRequest.Model = "mutate"
	_, _, err = p.PreLLMHook(newTestContext(), req)
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "frozen"), err.Error())
}

func BenchmarkStarlarkPreLLMHook(b *testing.B) {
	cases := []struct {
		name string
		src  string
		req  func() *schemas.BifrostRequest
	}{
		{"defined_noop", "def pre_llm_hook(ctx, req):\n    if req.model == 'never':\n        req.model = 'x'\n", func() *schemas.BifrostRequest { return newChatRequest("hi") }},
		{"match_miss", "MATCH = {'providers': ['anthropic']}\ndef pre_llm_hook(ctx, req):\n    req.model = 'x'\n", func() *schemas.BifrostRequest { return newChatRequest("hi") }},
		{"rewrite_model_1KB", "def pre_llm_hook(ctx, req):\n    req.model = 'gpt-4o-mini'\n", func() *schemas.BifrostRequest { return newChatRequest(strings.Repeat("x", 1<<10)) }},
		{"rewrite_model_1MB", "def pre_llm_hook(ctx, req):\n    req.model = 'gpt-4o-mini'\n", func() *schemas.BifrostRequest { return newChatRequest(strings.Repeat("x", 1<<20)) }},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			p := loadStarlark(b, tc.src, nil)
			ctx := newTestContext()
			req := tc.req()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				req.ChatRequest.Model = "gpt-4o"
				if _, _, err := p.PreLLMHook(ctx, req); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkStarlarkHTTPPreHookSetHeader(b *testing.B) {
	p := loadStarlark(b, "def http_pre_hook(ctx, req):\n    req.set_header('X-Plugin', '1')\n", nil)
	ctx := newTestContext()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		req := &schemas.HTTPRequest{Path: "/v1/chat/completions", Headers: map[string]string{"Content-Type": "application/json"}}
		if _, err := p.HTTPTransportPreHook(ctx, req); err != nil {
			b.Fatal(err)
		}
	}
}
