package internal

import (
	"bytes"
	"strings"
	"testing"
	"text/template"
)

type inner struct{ Name string }

type outer struct {
	*inner
	hidden string
}

func TestRenderTemplateMatchesTextTemplate(t *testing.T) {
	s := "text"
	var nilChan chan int
	var nilFunc func()
	data := map[string]any{
		"ptr":     &s,
		"nilval":  nil,
		"nilchan": nilChan,
		"nilfn":   nilFunc,
		"items":   map[string]any{"c": 3, "a": 1, "b": 2},
		"intmap":  map[int]string{3: "c", 1: "a", 2: "b"},
		"str":     "x",
	}
	tests := []string{
		`{{.ptr}}`,
		`{{.nilval}}`,
		`{{.missing}}`,
		`{{range .items}}{{.}}{{end}}`,
		`{{range .intmap}}{{.}}{{end}}`,
		`{{9007199254740993}}`,
		`{{1.5}}`,
		`{{if .nilchan}}yes{{else}}no{{end}}`,
		`{{if .nilfn}}yes{{else}}no{{end}}`,
	}
	for _, text := range tests {
		tmpl := template.Must(template.New("t").Parse(text))
		var want, got bytes.Buffer
		if err := tmpl.Execute(&want, data); err != nil {
			t.Fatalf("%s: text/template: %v", text, err)
		}
		if err := renderTemplate(&got, tmpl.Root, data); err != nil {
			t.Fatalf("%s: renderTemplate: %v", text, err)
		}
		if got.String() != want.String() {
			t.Errorf("%s: got %q, want %q", text, got.String(), want.String())
		}
	}
}

func TestRenderTemplateInvalidAccess(t *testing.T) {
	tests := map[string]any{
		`{{.str.summary}}`: map[string]any{"str": "x"},
		`{{.Name}}`:        outer{},
		`{{.hidden}}`:      outer{hidden: "h"},
		`{{.a}}`:           map[int]string{1: "a"},
	}
	for text, data := range tests {
		tmpl := template.Must(template.New("t").Parse(text))
		var got bytes.Buffer
		err := renderTemplate(&got, tmpl.Root, data)
		if err == nil || !strings.Contains(err.Error(), "smarterr:") {
			t.Errorf("%s: expected error, got %v", text, err)
		}
	}
}
