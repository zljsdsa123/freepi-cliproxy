package freepi

import "testing"

func TestMayBeOwnerConflict(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		{"", true},
		{"Th", true},
		{"This conversation belongs", true},
		{"This conversation belongs to another free-pi account.", true},
		{"This is a normal answer", false},
		{"Hello", false},
	}
	for _, tc := range cases {
		if got := MayBeOwnerConflict(tc.text); got != tc.want {
			t.Fatalf("MayBeOwnerConflict(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

func TestIsOwnerConflictText(t *testing.T) {
	if !IsOwnerConflictText("This conversation belongs to another free-pi account. Sharing or rotating accounts isn't allowed.") {
		t.Fatal("expected the placeholder to be recognised")
	}
	if IsOwnerConflictText("Sure, here is the answer.") {
		t.Fatal("a normal answer must not be mistaken for the placeholder")
	}
}

func TestOwnerConflictInReadsChoicesAndErrors(t *testing.T) {
	body := []byte(`{"choices":[{"message":{"content":"This conversation belongs to another free-pi account."}}],"usage":{}}`)
	if !OwnerConflictIn(body) {
		t.Fatal("expected a conflict in the completion body")
	}
	errBody := []byte(`{"error":{"message":"This conversation belongs to another free-pi account"}}`)
	if !OwnerConflictIn(errBody) {
		t.Fatal("expected a conflict in the error body")
	}
}

func TestLooksFake200(t *testing.T) {
	fake := []byte(`{"choices":[{"message":{"content":""}}],"usage":{"prompt_tokens":0,"completion_tokens":0}}`)
	if !LooksFake200(fake) {
		t.Fatal("expected an empty 200 to be recognised")
	}
	real := []byte(`{"choices":[{"message":{"content":"hello"}}],"usage":{"prompt_tokens":3,"completion_tokens":1}}`)
	if LooksFake200(real) {
		t.Fatal("a real completion must not be treated as fake")
	}
	reasoningOnly := []byte(`{"choices":[{"message":{"content":"","reasoning_content":"thinking"}}],"usage":{"prompt_tokens":3,"completion_tokens":4}}`)
	if LooksFake200(reasoningOnly) {
		t.Fatal("a reasoning-only answer is not an ad-gate fake 200")
	}
}
