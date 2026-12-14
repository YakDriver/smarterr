package internal

import (
	"context"
	"fmt"
	"reflect"
	"runtime"
	"testing"
	"text/template"

	"github.com/hashicorp/terraform-plugin-framework/diag"
)

func TestParseKeyvals(t *testing.T) {
	tests := []struct {
		name  string
		input []any
		want  map[string]any
	}{
		{
			name:  "Valid key-value pairs",
			input: []any{"id", "rds", "service", "Provider"},
			want:  map[string]any{"id": "rds", "service": "Provider"},
		},
		{
			name:  "Odd number of arguments",
			input: []any{"id", "rds", "service"},
			want:  map[string]any{"id": "rds"},
		},
		{
			name:  "Non-string key",
			input: []any{123, "rds", "service", "Provider"},
			want:  map[string]any{},
		},
		{
			name:  "Empty input",
			input: []any{},
			want:  map[string]any{},
		},
		{
			name:  "Duplicate keys",
			input: []any{"id", "rds", "id", "new_rds"},
			want:  map[string]any{"id": "new_rds"},
		},
		{
			name:  "Nil value",
			input: []any{"id", nil, "service", "Provider"},
			want:  map[string]any{"id": nil, "service": "Provider"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Call parseKeyvals
			got := parseKeyvals(context.Background(), tt.input...)

			// Verify the result
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("parseKeyvals() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestTokenResolve_BasicSources(t *testing.T) {
	//nolint:staticcheck // smarterr must use string keys for context to interoperate with host apps, per Go context best practices for libraries
	tests := []struct {
		name    string
		token   Token
		ctx     context.Context
		runtime *Runtime
		want    string
	}{
		{
			name:    "parameter found",
			token:   Token{Source: "parameter", Parameter: new("foo")},
			ctx:     context.Background(),
			runtime: NewRuntime(context.Background(), &Config{Parameters: []Parameter{{Name: "foo", Value: "bar"}}}, nil, nil),
			want:    "bar",
		},
		{
			name:    "parameter not found",
			token:   Token{Source: "parameter", Parameter: new("baz")},
			ctx:     context.Background(),
			runtime: NewRuntime(context.Background(), &Config{Parameters: []Parameter{{Name: "foo", Value: "bar"}}}, nil, nil),
			want:    "",
		},
		{
			name:    "context found",
			token:   Token{Source: "context", Context: new("key")},
			ctx:     context.WithValue(context.Background(), ContextKey("key"), "val"),
			runtime: NewRuntime(context.Background(), &Config{}, nil, nil),
			want:    "val",
		},
		{
			name:    "context not found",
			token:   Token{Source: "context", Context: new("missing")},
			ctx:     context.WithValue(context.Background(), ContextKey("key"), "val"),
			runtime: NewRuntime(context.Background(), &Config{}, nil, nil),
			want:    "",
		},
		{
			name:    "error present",
			token:   Token{Source: "error"},
			ctx:     context.Background(),
			runtime: NewRuntime(context.Background(), &Config{}, fmt.Errorf("fail"), nil),
			want:    "fail",
		},
		{
			name:    "error absent",
			token:   Token{Source: "error"},
			ctx:     context.Background(),
			runtime: NewRuntime(context.Background(), &Config{}, nil, nil),
			want:    "",
		},
		{
			name:    "arg found",
			token:   Token{Source: "arg", Arg: new("foo")},
			ctx:     context.Background(),
			runtime: NewRuntime(context.Background(), &Config{}, nil, "foo", "bar"),
			want:    "bar",
		},
		{
			name:    "arg not found",
			token:   Token{Source: "arg", Arg: new("baz")},
			ctx:     context.Background(),
			runtime: NewRuntime(context.Background(), &Config{}, nil, "foo", "bar"),
			want:    "",
		},
		{
			name:    "unknown source fallback",
			token:   Token{Source: "unknown"},
			ctx:     context.Background(),
			runtime: NewRuntime(context.Background(), &Config{}, nil, nil),
			want:    "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.token.Resolve(tc.ctx, tc.runtime)
			if got != tc.want {
				t.Errorf("Resolve() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRuntime_BuildTokenValueMap(t *testing.T) {
	ctxKey := ContextKey("ctxKey")
	ctx := context.WithValue(context.Background(), ctxKey, "ctxVal")
	cfg := &Config{
		Parameters: []Parameter{{Name: "param1", Value: "val1"}},
		Tokens: []Token{
			{Name: "param_token", Source: "parameter", Parameter: new("param1")},
			{Name: "ctx_token", Source: "context", Context: new("ctxKey")},
			{Name: "error_token", Source: "error"},
			{Name: "arg_token", Source: "arg", Arg: new("foo")},
			{Name: "missing_param", Source: "parameter", Parameter: new("notfound")},
			{Name: "missing_ctx", Source: "context", Context: new("notfound")},
			{Name: "missing_arg", Source: "arg", Arg: new("notfound")},
		},
	}
	err := fmt.Errorf("errVal")
	rt := NewRuntime(context.Background(), cfg, err, "foo", "bar")
	got := rt.BuildTokenValueMap(ctx)
	want := map[string]any{
		"param_token":   "val1",
		"ctx_token":     "ctxVal",
		"error_token":   "errVal",
		"arg_token":     "bar",
		"missing_param": "",
		"missing_ctx":   "",
		"missing_arg":   "",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("BuildTokenValueMap()[%q] = %v, want %v", k, got[k], v)
		}
	}
}

func TestTokenResolve_WithTransforms(t *testing.T) {
	toLower := "lower"
	stripPrefix := "strip_prefix"
	fixSpace := "fix_space"
	prefixVal := "PRE_"
	cfg := &Config{
		Parameters: []Parameter{{Name: "p", Value: "PRE_  Foo   Bar  "}},
		Transforms: []Transform{
			{
				Name:  stripPrefix,
				Steps: []TransformStep{{Type: "strip_prefix", Value: &prefixVal}},
			},
			{
				Name:  fixSpace,
				Steps: []TransformStep{{Type: "fix_space"}},
			},
			{
				Name:  toLower,
				Steps: []TransformStep{{Type: "lower"}},
			},
		},
	}
	token := Token{
		Name:       "t",
		Source:     "parameter",
		Parameter:  new("p"),
		Transforms: []string{stripPrefix, fixSpace, toLower},
	}
	rt := NewRuntime(context.Background(), cfg, nil, nil)
	got := token.Resolve(context.Background(), rt)
	want := "foo bar"
	if got != want {
		t.Errorf("Resolve() with transforms = %q, want %q", got, want)
	}
}

func TestTokenResolve_CallStackSource(t *testing.T) {
	// Setup a StackMatch that matches this test function
	stackMatchName := "testMatch"
	calledFromRegex := "TestTokenResolve_CallStackSource"
	displayVal := "matched!"
	cfg := &Config{
		StackMatches: []StackMatch{{
			Name:       stackMatchName,
			CalledFrom: calledFromRegex,
			Display:    displayVal,
		}},
		Tokens: []Token{{
			Name:         "stack_token",
			Source:       "call_stack",
			StackMatches: []string{stackMatchName},
		}},
	}
	rt := NewRuntime(context.Background(), cfg, nil, nil)
	token := cfg.Tokens[0]
	got := token.Resolve(context.Background(), rt)
	if got != displayVal {
		t.Errorf("Resolve() call_stack = %q, want %q", got, displayVal)
	}
}

func TestConfig_RenderTemplate_BasicAndFallback(t *testing.T) {
	cfg := &Config{
		Templates: []Template{{
			Name:   "hello",
			Format: "Hello, {{.name}}! Your id is {{.id}}.",
		}},
		Smarterr: &Smarterr{TokenErrorMode: new("placeholder")},
	}
	values := map[string]any{"name": "Alice"} // id is missing
	out, err := cfg.RenderTemplate(context.Background(), "hello", values)
	if err != nil {
		t.Fatalf("RenderTemplate error: %v", err)
	}
	want := "Hello, Alice! Your id is <id>."
	if out != want {
		t.Errorf("RenderTemplate output = %q, want %q", out, want)
	}
}

func TestConfig_RenderTemplate_AllVarsPresent(t *testing.T) {
	cfg := &Config{
		Templates: []Template{{
			Name:   "bye",
			Format: "Bye, {{.name}}! See you at {{.place}}.",
		}},
	}
	values := map[string]any{"name": "Bob", "place": "the park"}
	out, err := cfg.RenderTemplate(context.Background(), "bye", values)
	if err != nil {
		t.Fatalf("RenderTemplate error: %v", err)
	}
	want := "Bye, Bob! See you at the park."
	if out != want {
		t.Errorf("RenderTemplate output = %q, want %q", out, want)
	}
}

func TestConfig_RenderTemplate_TemplateNotFound(t *testing.T) {
	cfg := &Config{
		Templates: []Template{{Name: "exists", Format: "Hi"}},
	}
	_, err := cfg.RenderTemplate(context.Background(), "missing", map[string]any{})
	if err == nil || err.Error() != "template \"missing\" not found" {
		t.Errorf("Expected not found error, got: %v", err)
	}
}

func TestConfig_RenderTemplate_SyntaxError(t *testing.T) {
	cfg := &Config{
		Templates: []Template{
			{Name: "bad", Format: "{{.name"},
		},
	}
	_, err := cfg.RenderTemplate(context.Background(), "bad", map[string]any{"name": "X"})
	if err == nil {
		t.Errorf("Expected syntax error, got nil")
	}
}

func TestCollectTemplateVariables(t *testing.T) {
	tmpl, err := template.New("vars").Parse("Hello, {{.foo}} and {{.bar}}! {{if .baz}}{{.baz}}{{end}}")
	if err != nil {
		t.Fatalf("template parse error: %v", err)
	}
	vars := CollectTemplateVariables(tmpl)
	want := map[string]bool{"foo": true, "bar": true, "baz": true}
	for _, v := range vars {
		if !want[v] {
			t.Errorf("collectTemplateVariables: unexpected var %q", v)
		}
		delete(want, v)
	}
	for v := range want {
		t.Errorf("collectTemplateVariables: missing var %q", v)
	}
}

func TestTokenResolve_HintsSource(t *testing.T) {
	errStr := "operation error RDS: ModifyDBCluster, https response error StatusCode: 400, RequestID: abc-123, api error InvalidParameterCombination: You can't change your Performance Insights KMS key."
	contains := "can't change your Performance Insights KMS key"
	regex := "ModifyDBCluster.*InvalidParameterCombination"
	cfg := &Config{
		Hints: []Hint{
			{Name: "abc", ErrorContains: &contains, Suggestion: "Make sure you..."},
			{Name: "bcd", RegexMatch: &regex, Suggestion: "Your parameters aren't right..."},
		},
		Tokens: []Token{
			{Name: "suggest", Source: "hints"},
		},
	}
	rt := NewRuntime(context.Background(), cfg, fmt.Errorf("%s", errStr), nil)
	ctx := context.Background()
	val := cfg.Tokens[0].Resolve(ctx, rt)
	want := "Make sure you...\nYour parameters aren't right..."
	if val != want {
		t.Errorf("expected suggestions:\n%q\ngot:\n%q", want, val)
	}
}

func TestProcessStackMatches_CalledFromPreference(t *testing.T) {
	matches := []StackMatch{
		{Name: "create", CalledFrom: "resource[a-zA-Z0-9]*Create", Display: "creating"},
		{Name: "read", CalledFrom: "resource[a-zA-Z0-9]*Read", Display: "reading"},
		{Name: "wait", CalledFrom: "wait.*", Display: "waiting during operation"},
		{Name: "find", CalledFrom: "find.*", Display: "finding during operation"},
		{Name: "set", CalledFrom: "Set", Display: "setting during operation"},
	}

	tests := []struct {
		name   string
		frames []runtime.Frame
		want   string
	}{
		{
			name:   "match wait subaction",
			frames: []runtime.Frame{{Function: "waitForSomething"}, {Function: "resourceFooCreate"}},
			want:   "waiting during operation",
		},
		{
			name:   "match find subaction",
			frames: []runtime.Frame{{Function: "findBar"}, {Function: "resourceFooRead"}},
			want:   "finding during operation",
		},
		{
			name:   "match set subaction",
			frames: []runtime.Frame{{Function: "Set"}, {Function: "resourceBarRead"}},
			want:   "setting during operation",
		},
		{
			name:   "fallback to create",
			frames: []runtime.Frame{{Function: "resourceFooCreate"}},
			want:   "creating",
		},
		{
			name:   "fallback to read",
			frames: []runtime.Frame{{Function: "resourceFooRead"}},
			want:   "reading",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			display, err := processStackMatches(matches, tc.frames)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if display != tc.want {
				t.Errorf("got %q, want %q", display, tc.want)
			}
		})
	}
}

type mockDiag struct{}
type Severity int

func (Severity) String() string {
	return SeverityError
}

func (mockDiag) Summary() string            { return "Something went wrong" }
func (mockDiag) Detail() string             { return "A detailed explanation" }
func (mockDiag) Severity() diag.Severity    { return 1 }
func (mockDiag) Equal(diag.Diagnostic) bool { return true }

func TestTokenResolve_DiagnosticSource(t *testing.T) {
	cfg := &Config{
		Transforms: []Transform{
			{
				Name:  "upper",
				Steps: []TransformStep{{Type: "upper"}},
			},
			{
				Name:  "lower",
				Steps: []TransformStep{{Type: "lower"}},
			},
		},
	}
	token := Token{
		Name:   "diag",
		Source: "diagnostic",
		FieldTransforms: map[string][]string{
			"summary": {"upper"},
			"detail":  {"lower"},
		},
	}
	rt := NewRuntimeForDiagnostic(context.Background(), cfg, mockDiag{})
	ctx := context.Background()
	val := token.Resolve(ctx, rt)
	diagMap, ok := val.(map[string]any)
	if !ok {
		t.Fatalf("diagnostic token did not return map[string]any, got %T", val)
	}
	if diagMap["summary"] != "SOMETHING WENT WRONG" {
		t.Errorf("summary transform failed: got %q, want %q", diagMap["summary"], "SOMETHING WENT WRONG")
	}
	if diagMap["detail"] != "a detailed explanation" {
		t.Errorf("detail transform failed: got %q, want %q", diagMap["detail"], "a detailed explanation")
	}
	if diagMap["severity"] != "Error" {
		t.Errorf("severity should be unchanged: got %q, want %q", diagMap["severity"], "Error")
	}
}

// TestTokenResolve_ParameterEmptyVsMissing verifies a parameter that is present
// but set to "" resolves to "" (its configured value), while a genuinely absent
// parameter reports the not-found fallback. Testing value == "" for "not found"
// conflated the two; the difference is observable under a non-default
// token_error_mode.
func TestTokenResolve_ParameterEmptyVsMissing(t *testing.T) {
	cfg := &Config{
		Parameters: []Parameter{{Name: "present", Value: ""}},
		Smarterr:   &Smarterr{TokenErrorMode: new("detailed")},
	}
	rt := NewRuntime(context.Background(), cfg, nil, nil)

	present := Token{Name: "svc", Source: "parameter", Parameter: new("present")}
	if got := present.Resolve(context.Background(), rt); got != "" {
		t.Errorf("found-but-empty parameter: got %q, want %q", got, "")
	}

	missing := Token{Name: "svc", Source: "parameter", Parameter: new("absent")}
	want := "[unresolved token: svc] (parameter not found in config)"
	if got := missing.Resolve(context.Background(), rt); got != want {
		t.Errorf("missing parameter: got %q, want %q", got, want)
	}
}

func TestConfig_RenderTemplate_NonReflectiveRenderer(t *testing.T) {
	// Mirrors terraform-provider-aws's internal/service/smarterr.hcl
	// error_detail/diagnostic_detail templates: an {{if}} conditional
	// plus a nested map field path (.diag.summary), the actual
	// production shape the non-reflective renderer in
	// exec_norefmethod.go has to support faithfully.
	cfg := &Config{
		Templates: []Template{{
			Name:   "detail",
			Format: `{{if .identifier}}ID: {{.identifier}}` + "\n" + `{{end}}Cause:{{if .subaction}} While {{.subaction}},{{end}} {{.diag.summary}}`,
		}},
		Smarterr: &Smarterr{TokenErrorMode: new("placeholder")},
	}

	t.Run("with identifier and subaction", func(t *testing.T) {
		values := map[string]any{
			"identifier": "abc123",
			"subaction":  "creating",
			"diag":       map[string]any{"summary": "something broke"},
		}
		out, err := cfg.RenderTemplate(context.Background(), "detail", values)
		if err != nil {
			t.Fatalf("RenderTemplate error: %v", err)
		}
		want := "ID: abc123\nCause: While creating, something broke"
		if out != want {
			t.Errorf("RenderTemplate output = %q, want %q", out, want)
		}
	})

	t.Run("without identifier or subaction", func(t *testing.T) {
		// Explicit empty strings, not omitted keys: smarterr's own
		// fallback pre-population (CollectTemplateVariables) fills in
		// any referenced-but-absent var with a non-empty placeholder
		// before rendering even starts - including vars only
		// referenced inside an {{if}} guard - so an omitted key would
		// exercise that fallback behavior instead of the false branch
		// this test is for.
		values := map[string]any{
			"identifier": "",
			"subaction":  "",
			"diag":       map[string]any{"summary": "something broke"},
		}
		out, err := cfg.RenderTemplate(context.Background(), "detail", values)
		if err != nil {
			t.Fatalf("RenderTemplate error: %v", err)
		}
		want := "Cause: something broke"
		if out != want {
			t.Errorf("RenderTemplate output = %q, want %q", out, want)
		}
	})
}
