package starlarkrt

import (
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/canonical/starlark/starlark"
	"github.com/canonical/starlark/syntax"
)

func compile(t testing.TB, src string, recursion bool) starlark.StringDict {
	t.Helper()
	opts := &syntax.FileOptions{TopLevelControl: true, While: true, Set: true, Recursion: recursion}
	_, program, err := starlark.SourceProgramOptions(opts, "test.star", src, Modules.Has)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	globals, err := program.Init(NewThread("init", 1_000_000, 64<<20), Modules)
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	globals.Freeze()
	return globals
}

func TestArmReusesThreadAcrossCalls(t *testing.T) {
	globals := compile(t, "def f(x):\n    return x + 1\n", false)
	thread := NewThread("reuse", 0, 0)
	for i := 0; i < 5; i++ {
		if !Arm(thread, 1000, 1<<20) {
			t.Fatalf("call %d: thread could not be armed", i)
		}
		got, err := starlark.Call(thread, globals["f"], starlark.Tuple{starlark.MakeInt(i)}, nil)
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		if got.String() != starlark.MakeInt(i+1).String() {
			t.Fatalf("call %d: got %s", i, got)
		}
	}
}

func TestArmBudgetIsPerCall(t *testing.T) {
	// Each call runs well under its own budget; together they exceed it, so a
	// budget that were not reset per call would stop a later call.
	globals := compile(t, "def f():\n    n = 0\n    for i in range(200):\n        n += i\n    return n\n", false)
	thread := NewThread("budget", 0, 0)
	steps := int64(2000)
	for i := 0; i < 20; i++ {
		if !Arm(thread, steps, 1<<20) {
			t.Fatalf("call %d: thread could not be armed", i)
		}
		if _, err := starlark.Call(thread, globals["f"], nil, nil); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
}

func TestArmRefusesThreadThatHitALimit(t *testing.T) {
	globals := compile(t, "def spin():\n    while True:\n        pass\n", false)
	thread := NewThread("spin", 0, 0)
	if !Arm(thread, 1000, 1<<20) {
		t.Fatal("fresh thread could not be armed")
	}
	_, err := starlark.Call(thread, globals["spin"], nil, nil)
	if !errors.Is(err, starlark.ErrSafety) {
		t.Fatalf("expected a step limit error, got %v", err)
	}
	if Arm(thread, 1000, 1<<20) {
		t.Fatal("a thread that hit its step limit must not be reused")
	}
}

func TestArmRefusesCancelledThread(t *testing.T) {
	thread := NewThread("cancelled", 0, 0)
	thread.Cancel("done")
	if Arm(thread, 1000, 1<<20) {
		t.Fatal("a cancelled thread must not be reused")
	}
}

func TestNewThreadRejectsUnsafeBuiltin(t *testing.T) {
	unsafe := starlark.NewBuiltin("unsafe", func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
		return starlark.None, nil
	})
	_, err := starlark.Call(NewThread("safety", 1000, 1<<20), unsafe, nil, nil)
	if !errors.Is(err, starlark.ErrSafety) {
		t.Fatalf("expected a safety error, got %v", err)
	}
}

func TestModulesRunUnderSafety(t *testing.T) {
	globals := compile(t, "def f():\n    return json.encode({'a': math.floor(1.5)})\n", false)
	got, err := starlark.Call(NewThread("modules", 10000, 1<<20), globals["f"], nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.(starlark.String) != `{"a":1}` {
		t.Fatalf("got %s", got)
	}
}

func TestFrozenGlobalsAreSharedReadOnly(t *testing.T) {
	globals := compile(t, "SEEN = []\ndef f(x):\n    SEEN.append(x)\n", false)
	_, err := starlark.Call(NewThread("frozen", 1000, 1<<20), globals["f"], starlark.Tuple{starlark.String("x")}, nil)
	if err == nil || !strings.Contains(err.Error(), "frozen") {
		t.Fatalf("expected a frozen-list error, got %v", err)
	}
}

func TestFrozenProgramConcurrentCalls(t *testing.T) {
	globals := compile(t, "def f(x):\n    return x + '-x'\n", false)
	var wg sync.WaitGroup
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			thread := NewThread("concurrent", 0, 0)
			want := strings.Repeat("a", g) + "-x"
			for i := 0; i < 50; i++ {
				if !Arm(thread, 1000, 1<<20) {
					t.Error("thread could not be armed")
					return
				}
				got, err := starlark.Call(thread, globals["f"], starlark.Tuple{starlark.String(strings.Repeat("a", g))}, nil)
				if err != nil {
					t.Error(err)
					return
				}
				if string(got.(starlark.String)) != want {
					t.Errorf("got %s, want %s", got, want)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}

func newTestConversion(thread *starlark.Thread, maxValueBytes, maxDepth int, subject string, custom FromGoFunc) *Conversion {
	c := NewConversion(thread, maxValueBytes, maxDepth, &ConversionOptions{Subject: subject, FromGo: custom})
	return &c
}

func TestConversionRoundTrip(t *testing.T) {
	thread := NewThread("convert", 0, 0)
	in := map[string]interface{}{
		"s":    "text",
		"n":    int64(7),
		"f":    1.5,
		"b":    true,
		"none": nil,
		"list": []interface{}{"a", int64(2)},
		"map":  map[string]interface{}{"k": "v"},
	}
	value, err := newTestConversion(thread, 1<<20, 16, "test", nil).FromGo(in, 0)
	if err != nil {
		t.Fatal(err)
	}
	out, err := newTestConversion(thread, 1<<20, 16, "test", nil).ToGo(value, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("round trip changed the value:\n in: %#v\nout: %#v", in, out)
	}
}

func TestConversionLimitsNameTheSubject(t *testing.T) {
	thread := NewThread("convert", 0, 0)
	_, err := newTestConversion(thread, 64, 16, "plugin", nil).ToGo(starlark.String(strings.Repeat("x", 100)), 0)
	if err == nil || err.Error() != "plugin value exceeds size limit" {
		t.Fatalf("got %v", err)
	}
	nested := starlark.NewList(nil)
	for i := 0; i < 5; i++ {
		nested = starlark.NewList([]starlark.Value{nested})
	}
	_, err = newTestConversion(thread, 1<<20, 3, "plugin", nil).ToGo(nested, 0)
	if err == nil || !strings.Contains(err.Error(), "plugin value exceeds nesting limit") {
		t.Fatalf("got %v", err)
	}
}

func TestConversionCustomFromGo(t *testing.T) {
	type marker struct{}
	custom := func(v interface{}) (starlark.Value, int, bool) {
		if _, ok := v.(marker); ok {
			return starlark.String("marker"), len("marker"), true
		}
		return nil, 0, false
	}
	thread := NewThread("convert", 0, 0)
	got, err := newTestConversion(thread, 1<<20, 16, "test", custom).FromGo([]interface{}{marker{}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got.(*starlark.List).Index(0) != starlark.String("marker") {
		t.Fatalf("got %s", got)
	}
	_, err = newTestConversion(thread, 1<<20, 16, "test", custom).FromGo(struct{}{}, 0)
	if err == nil || !strings.Contains(err.Error(), "unsupported test Go value type") {
		t.Fatalf("got %v", err)
	}
}

func TestTracebackKeepsOutermostAndInnermostFrames(t *testing.T) {
	src := "def a():\n    b()\ndef b():\n    c()\ndef c():\n    d()\ndef d():\n    e()\ndef e():\n    fail('boom')\n"
	globals := compile(t, src, false)
	_, err := starlark.Call(NewThread("trace", 10000, 1<<20), globals["a"], nil, nil)
	if err == nil {
		t.Fatal("expected an error")
	}
	got := Traceback(err, 3)
	for _, want := range []string{"Traceback (most recent call last):", "in a\n", "more frames", "in e\n", "Error: fail: boom"} {
		if !strings.Contains(got, want) {
			t.Fatalf("traceback missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "in c\n") {
		t.Fatalf("traceback kept a middle frame:\n%s", got)
	}
}

func TestTracebackLeavesNonEvalErrorsAlone(t *testing.T) {
	if got := Traceback(errors.New("plain"), 6); got != "plain" {
		t.Fatalf("got %q", got)
	}
}

func BenchmarkCallFreshThread(b *testing.B) {
	globals := compile(b, "def f(x):\n    return x\n", false)
	fn := globals["f"]
	args := starlark.Tuple{starlark.String("x")}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := starlark.Call(NewThread("bench", 1000, 1<<20), fn, args, nil); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCallArmedThread(b *testing.B) {
	globals := compile(b, "def f(x):\n    return x\n", false)
	fn := globals["f"]
	args := starlark.Tuple{starlark.String("x")}
	thread := NewThread("bench", 0, 0)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if !Arm(thread, 1000, 1<<20) {
			b.Fatal("thread could not be armed")
		}
		if _, err := starlark.Call(thread, fn, args, nil); err != nil {
			b.Fatal(err)
		}
	}
}

func TestConversionCustomToGo(t *testing.T) {
	marker := starlark.String("host")
	opts := &ConversionOptions{Subject: "test", ToGo: func(v starlark.Value) (interface{}, int, bool, error) {
		if _, ok := v.(*starlark.Builtin); ok {
			return "builtin", len("builtin"), true, nil
		}
		return nil, 0, false, nil
	}}
	host := starlark.NewBuiltin(string(marker), func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
		return starlark.None, nil
	})
	c := NewConversion(NewThread("convert", 0, 0), 1<<20, 16, opts)
	got, err := c.ToGo(starlark.NewList([]starlark.Value{host}), 0)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []interface{}{"builtin"}) {
		t.Fatalf("got %#v", got)
	}
	c = NewConversion(NewThread("convert", 0, 0), 1<<20, 16, &ConversionOptions{Subject: "test"})
	if _, err := c.ToGo(host, 0); err == nil || !strings.Contains(err.Error(), "unsupported test value type") {
		t.Fatalf("got %v", err)
	}
}
