package console

import (
	"strings"
	"testing"
)

func withInput(t *testing.T, s string) {
	t.Helper()
	old := input
	input = strings.NewReader(s)
	t.Cleanup(func() { input = old })
}

func TestSelectWithDefaultValueUsesDefaultOnEOF(t *testing.T) {
	withInput(t, "")

	var v int
	if err := SelectWithDefaultValue(&v, "value", 42); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if v != 42 {
		t.Errorf("value = %d, want default 42", v)
	}
}

func TestSelectWithDefaultValueUsesDefaultOnEmptyLine(t *testing.T) {
	withInput(t, "\n")

	var v int
	if err := SelectWithDefaultValue(&v, "value", 7); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if v != 7 {
		t.Errorf("value = %d, want default 7", v)
	}
}

func TestSelectWithDefaultValueReadsInput(t *testing.T) {
	withInput(t, "13\n")

	var v int
	if err := SelectWithDefaultValue(&v, "value", 0); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if v != 13 {
		t.Errorf("value = %d, want 13", v)
	}
}

func TestConfirm(t *testing.T) {
	tests := []struct {
		name          string
		input         string
		defaultAnswer bool
		want          bool
	}{
		{name: "yes", input: "y\n", defaultAnswer: false, want: true},
		{name: "no uppercase", input: "N\n", defaultAnswer: true, want: false},
		{name: "empty uses default true", input: "\n", defaultAnswer: true, want: true},
		{name: "empty uses default false", input: "\n", defaultAnswer: false, want: false},
		{name: "eof uses default", input: "", defaultAnswer: true, want: true},
		{name: "invalid then yes", input: "maybe\ny\n", defaultAnswer: false, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withInput(t, tt.input)
			if got := Confirm("confirm?", tt.defaultAnswer); got != tt.want {
				t.Errorf("Confirm = %v, want %v", got, tt.want)
			}
		})
	}
}
