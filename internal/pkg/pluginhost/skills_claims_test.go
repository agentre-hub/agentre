package pluginhost

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHost_SkillsCarryTheClaimsTheyTeach(t *testing.T) {
	dir := t.TempDir()
	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	writeFile("ui/index.html", "<!doctype html><title>demo</title>")
	writeFile("skills/draw/SKILL.md", "---\ndescription: Draw visual output\n---\n# Draw\n")
	writeFile("skills/notes/SKILL.md", "---\ndescription: Plain notes helper\n---\n# Notes\n")
	writeFile("plugin.json", `{
  "name": "visual-demo",
  "version": "1.0.0",
  "extensions": {
    "com.agentrehub": {
      "ui": {
        "api": 1,
        "entry": "ui/index.html",
        "claims": [{"placement": "tag", "name": "demo-widget", "requiredBySkills": ["draw"]}],
        "actions": []
      }
    }
  }
}`)

	h := New(Options{})
	t.Cleanup(func() { _ = h.Close(context.Background()) })

	h.Apply([]Definition{{
		SyncID:  "plg-vis",
		Key:     "visual-demo",
		Name:    "Visual Demo",
		Version: "1.0.0",
		Enabled: true,
		Dir:     dir,
	}})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.WaitSettled(ctx); err != nil {
		t.Fatalf("WaitSettled: %v", err)
	}
	if st := h.Status("plg-vis"); st.State != StateReady {
		t.Fatalf("Status = %+v, want ready", st)
	}

	skills := h.Skills("plg-vis")
	if len(skills) != 2 {
		t.Fatalf("Skills = %+v, want 2 skills", skills)
	}
	byName := make(map[string]Skill, len(skills))
	for _, sk := range skills {
		byName[sk.Name] = sk
	}
	if got := byName["draw"].RequiresClaims; len(got) != 1 || got[0].Name != "demo-widget" {
		t.Fatalf("draw.RequiresClaims = %+v", got)
	}
	if got := byName["notes"].RequiresClaims; len(got) != 0 {
		t.Fatalf("notes.RequiresClaims = %+v", got)
	}
}
