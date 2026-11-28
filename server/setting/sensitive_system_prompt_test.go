package setting

import "testing"

func TestSensitiveSystemPromptForGroup(t *testing.T) {
	oldEnabled := SensitiveSystemPromptEnabled
	oldOverride := SensitiveSystemPromptOverrideEnabled
	oldGroups := append([]string{}, SensitiveSystemPromptGroups...)
	oldPrompt := SensitiveSystemPrompt
	defer func() {
		SensitiveSystemPromptEnabled = oldEnabled
		SensitiveSystemPromptOverrideEnabled = oldOverride
		SensitiveSystemPromptGroups = oldGroups
		SensitiveSystemPrompt = oldPrompt
	}()

	SensitiveSystemPromptEnabled = true
	SensitiveSystemPromptOverrideEnabled = true
	SensitiveSystemPromptGroupsFromString("default\ngpt-vip, codex")
	SensitiveSystemPrompt = "policy"

	prompt, override, ok := SensitiveSystemPromptForGroup("gpt-vip")
	if !ok {
		t.Fatal("expected group to match")
	}
	if prompt != "policy" {
		t.Fatalf("prompt = %q, want policy", prompt)
	}
	if !override {
		t.Fatal("override = false, want true")
	}

	_, _, ok = SensitiveSystemPromptForGroup("other")
	if ok {
		t.Fatal("unexpected group match")
	}
}

func TestSensitiveSystemPromptForGroupWildcard(t *testing.T) {
	oldEnabled := SensitiveSystemPromptEnabled
	oldGroups := append([]string{}, SensitiveSystemPromptGroups...)
	oldPrompt := SensitiveSystemPrompt
	defer func() {
		SensitiveSystemPromptEnabled = oldEnabled
		SensitiveSystemPromptGroups = oldGroups
		SensitiveSystemPrompt = oldPrompt
	}()

	SensitiveSystemPromptEnabled = true
	SensitiveSystemPromptGroupsFromString("*")
	SensitiveSystemPrompt = "policy"

	if _, _, ok := SensitiveSystemPromptForGroup("any-group"); !ok {
		t.Fatal("expected wildcard group to match")
	}
}

func TestMergeSystemPrompts(t *testing.T) {
	got := MergeSystemPrompts("policy", "existing")
	want := "policy\n\nexisting"
	if got != want {
		t.Fatalf("MergeSystemPrompts() = %q, want %q", got, want)
	}

	if got := MergeSystemPrompts("", "existing"); got != "existing" {
		t.Fatalf("empty injected prompt merge = %q, want existing", got)
	}
	if got := MergeSystemPrompts("policy", ""); got != "policy" {
		t.Fatalf("empty existing prompt merge = %q, want policy", got)
	}
}
