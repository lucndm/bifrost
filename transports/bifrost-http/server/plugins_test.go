package server

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/logstore"
	dynamicPlugins "github.com/maximhq/bifrost/framework/plugins"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/lib"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/lib/libtest"
)

// TestLoggingPluginConfigTakesCaptureClientIPFromLogsStore pins that every load of the logging plugin, a reload from the
// stored plugin config included, follows logs_store.capture_client_ip rather than whatever the plugin config carries.
func TestLoggingPluginConfigTakesCaptureClientIPFromLogsStore(t *testing.T) {
	for _, capture := range []bool{true, false} {
		bifrostConfig := &lib.Config{LogsStoreConfig: &logstore.Config{CaptureClientIP: capture}}
		// A stored plugin config, as a reload decodes it: no capture_client_ip, or a stale one.
		for _, stored := range []map[string]any{{}, {"capture_client_ip": !capture}} {
			got, err := loggingPluginConfig(stored, bifrostConfig)
			if err != nil {
				t.Fatalf("loggingPluginConfig(%v): %v", stored, err)
			}
			if got.CaptureClientIP != capture {
				t.Errorf("logs_store capture=%t, stored %v: CaptureClientIP = %t, want %t", capture, stored, got.CaptureClientIP, capture)
			}
		}
	}
	got, err := loggingPluginConfig(map[string]any{"capture_client_ip": true}, &lib.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if got.CaptureClientIP {
		t.Error("without a logs_store config, capture stays off")
	}
}

// TestGovernanceLogTimestampPrecisionFollowsTheLogsStore pins that governance compares charges
// with resets at ClickHouse's millisecond timestamps only when a ClickHouse logs store is open.
func TestGovernanceLogTimestampPrecisionFollowsTheLogsStore(t *testing.T) {
	open := struct{ logstore.LogStore }{}
	for _, tc := range []struct {
		name   string
		config *lib.Config
		want   time.Duration
	}{
		{"clickhouse", &lib.Config{LogsStore: open, LogsStoreConfig: &logstore.Config{Type: logstore.LogStoreTypeClickHouse}}, time.Millisecond},
		{"postgres", &lib.Config{LogsStore: open, LogsStoreConfig: &logstore.Config{Type: logstore.LogStoreTypePostgres}}, 0},
		{"clickhouse not open", &lib.Config{LogsStoreConfig: &logstore.Config{Type: logstore.LogStoreTypeClickHouse}}, 0},
		{"no logs store", &lib.Config{}, 0},
	} {
		if got := GovernanceLogTimestampPrecision(tc.config); got != tc.want {
			t.Errorf("%s: precision = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// declaringDynamicPlugin is a .so adapter, which has every hook method, that declares only kinds.
type declaringDynamicPlugin struct {
	*dynamicPlugins.DynamicPlugin
	name  string
	kinds []schemas.PluginType
}

func (p *declaringDynamicPlugin) GetName() string { return p.name }
func (p *declaringDynamicPlugin) Cleanup() error  { return nil }
func (p *declaringDynamicPlugin) DeclaresPluginType(t schemas.PluginType) bool {
	return slices.Contains(p.kinds, t)
}

func TestInferPluginTypesHonoursDeclaredKinds(t *testing.T) {
	plain := &declaringDynamicPlugin{DynamicPlugin: &dynamicPlugins.DynamicPlugin{}, name: "all"}
	// Without a declarer every interface the Go type has counts.
	all := InferPluginTypes(struct{ *dynamicPlugins.DynamicPlugin }{plain.DynamicPlugin})
	want := []schemas.PluginType{schemas.PluginTypeLLM, schemas.PluginTypeMCP, schemas.PluginTypeA2A, schemas.PluginTypeHTTP}
	if !slices.Equal(all, want) {
		t.Fatalf("InferPluginTypes(.so adapter) = %v, want %v", all, want)
	}
	plain.kinds = []schemas.PluginType{schemas.PluginTypeHTTP}
	if got := InferPluginTypes(plain); !slices.Equal(got, []schemas.PluginType{schemas.PluginTypeHTTP}) {
		t.Fatalf("InferPluginTypes(HTTP only) = %v", got)
	}
	plain.kinds = nil
	if got := InferPluginTypes(plain); len(got) != 0 {
		t.Fatalf("InferPluginTypes(no hooks) = %v, want none", got)
	}
}

func TestTouchesObservabilityCoversTheReplacedInstance(t *testing.T) {
	observing := &declaringDynamicPlugin{DynamicPlugin: &dynamicPlugins.DynamicPlugin{}, name: "p", kinds: []schemas.PluginType{schemas.PluginTypeObservability}}
	silent := &declaringDynamicPlugin{DynamicPlugin: &dynamicPlugins.DynamicPlugin{}, name: "p", kinds: []schemas.PluginType{schemas.PluginTypeLLM}}
	for _, tc := range []struct {
		name             string
		previous, plugin schemas.BasePlugin
		want             bool
	}{
		{"new instance observes", nil, observing, true},
		{"replaced instance observed", observing, silent, true},
		{"neither observes", silent, silent, false},
		{"first load without Inject", nil, silent, false},
	} {
		if got := touchesObservability(tc.previous, tc.plugin); got != tc.want {
			t.Errorf("%s: touchesObservability = %t, want %t", tc.name, got, tc.want)
		}
	}
}

const serverTestStarlarkScript = "def pre_llm_hook(ctx, req):\n    req.model = 'gpt-4o-mini'\n"

func TestInstantiatePluginFromSourceLoadsStarlark(t *testing.T) {
	prev := logger
	logger = noopTestLogger{}
	defer func() { logger = prev }()
	cfg := &lib.Config{StarlarkLoader: dynamicPlugins.NewStarlarkPluginLoader(nil)}
	src := serverTestStarlarkScript
	plugin, err := InstantiatePluginFromSource(context.Background(), "rewrite", &schemas.PluginSource{Source: &src}, map[string]any{"n": 1}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := plugin.(*dynamicPlugins.StarlarkPlugin); !ok {
		t.Fatalf("plugin = %T, want a Starlark plugin", plugin)
	}
	if plugin.GetName() != "rewrite" {
		t.Errorf("name = %q, want the configured one", plugin.GetName())
	}
	if got := InferPluginTypes(plugin); !slices.Equal(got, []schemas.PluginType{schemas.PluginTypeLLM}) {
		t.Errorf("types = %v, want only llm", got)
	}
}

func TestInstantiatePluginFromSourceRefusesAnInvalidSource(t *testing.T) {
	prev := logger
	logger = noopTestLogger{}
	defer func() { logger = prev }()
	cfg := &lib.Config{StarlarkLoader: dynamicPlugins.NewStarlarkPluginLoader(nil)}
	goType := schemas.CustomPluginTypeGo
	_, err := InstantiatePluginFromSource(context.Background(), "bad", &schemas.PluginSource{Type: &goType}, nil, cfg)
	if !errors.Is(err, lib.ErrInvalidPluginConfig) {
		t.Fatalf("err = %v, want an invalid plugin config error", err)
	}
	src := serverTestStarlarkScript
	_, err = InstantiatePluginFromSource(context.Background(), "nostar", &schemas.PluginSource{Source: &src}, nil, &lib.Config{})
	if err == nil || !strings.Contains(err.Error(), "starlark plugins are not available") {
		t.Fatalf("err = %v, want starlark unavailable", err)
	}
}

// TestLoadCustomPluginsStarlark pins boot loading: an enabled script is loaded under its
// configured name, and a disabled one is reported disabled without being fetched or run.
func TestLoadCustomPluginsStarlark(t *testing.T) {
	prev := logger
	logger = noopTestLogger{}
	defer func() { logger = prev }()
	enabled, disabled := serverTestStarlarkScript, "fail('must not run')\n"
	cfg := libtest.FileOnly(t, &lib.Config{StarlarkLoader: dynamicPlugins.NewStarlarkPluginLoader(nil)}, nil, nil)
	cfg.PluginConfigs = []*schemas.PluginConfig{
		{Name: "script-on", Enabled: true, Source: &enabled},
		{Name: "script-off", Enabled: false, Source: &disabled},
	}
	s := &BifrostHTTPServer{Config: cfg}
	if err := s.loadCustomPlugins(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.FindPluginByName("script-on"); err != nil {
		t.Errorf("enabled script not loaded: %v", err)
	}
	if _, err := cfg.FindPluginByName("script-off"); err == nil {
		t.Error("a disabled script must not be loaded")
	}
	statuses := map[string]schemas.PluginStatus{}
	for _, st := range cfg.GetPluginStatus() {
		statuses[st.Name] = st
	}
	if statuses["script-on"].Status != schemas.PluginStatusActive {
		t.Errorf("script-on status = %+v, want active", statuses["script-on"])
	}
	if statuses["script-off"].Status != schemas.PluginStatusDisabled {
		t.Errorf("script-off status = %+v, want disabled", statuses["script-off"])
	}
}
