package main

import (
	"reflect"
	"testing"
)

func TestReorderFlagsFirst(t *testing.T) {
	boolFlags := map[string]bool{
		"deep": true, "no-ai": true, "no-github": true,
	}

	in := []string{"src/auth.go:42", "--deep", "--model", "qwen2.5-coder:7b", "--no-ai"}
	got := reorderFlagsFirst(in, boolFlags)
	want := []string{"--deep", "--model", "qwen2.5-coder:7b", "--no-ai", "src/auth.go:42"}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("reorderFlagsFirst() = %v, want %v", got, want)
	}
}
