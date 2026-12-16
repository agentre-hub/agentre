package pluginhost

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHost_SkillsAndReadSkill(t *testing.T) {
	pluginDir := t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("outside-secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 构建一个合法的仅含技能的插件目录。
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.json"), []byte(`{
		"name": "skill-only",
		"version": "1.0.0",
		"description": "Skill test plugin"
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	skillDir := filepath.Join(pluginDir, "skills", "guide")
	if err := os.MkdirAll(filepath.Join(skillDir, "refs"), 0o700); err != nil {
		t.Fatal(err)
	}
	skillContent := "---\ndescription: How to use this plugin\n---\n# Guide\nHello skill.\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "refs", "extra.md"), []byte("Extra reference"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 超过 256 KiB 的大文件。
	if err := os.WriteFile(filepath.Join(skillDir, "huge.txt"), []byte(strings.Repeat("x", MaxSkillReadBytes+10)), 0o600); err != nil {
		t.Fatal(err)
	}
	// 二进制文件。
	if err := os.WriteFile(filepath.Join(skillDir, "bin.dat"), []byte{0x00, 0xff, 0xfe, 0x01}, 0o600); err != nil {
		t.Fatal(err)
	}

	h := New(Options{})
	defer func() { _ = h.Close(context.Background()) }()

	h.Apply([]Definition{{
		SyncID:  "p-skill",
		Key:     "skill-only",
		Name:    "Skill Only",
		Version: "1.0.0",
		Enabled: true,
		Dir:     pluginDir,
	}})
	if err := h.WaitSettled(context.Background()); err != nil {
		t.Fatalf("WaitSettled: %v", err)
	}

	if st := h.Status("p-skill"); st.State != StateReady {
		t.Fatalf("skills-only plugin State = %q, want ready (reason=%q)", st.State, st.Reason)
	}

	// 验证 Skills 列表返回 {Name, Description}。
	skills := h.Skills("p-skill")
	if len(skills) != 1 || skills[0].Name != "guide" || skills[0].Description != "How to use this plugin" {
		t.Fatalf("Skills = %+v, want [{guide How to use this plugin}]", skills)
	}

	// 默认路径（""）读 SKILL.md，以及子目录相对路径。
	gotMain, err := h.ReadSkill("p-skill", "guide", "")
	if err != nil || gotMain != skillContent {
		t.Fatalf("ReadSkill default: got=%q err=%v", gotMain, err)
	}
	gotExtra, err := h.ReadSkill("p-skill", "guide", "refs/extra.md")
	if err != nil || gotExtra != "Extra reference" {
		t.Fatalf("ReadSkill refs/extra.md: got=%q err=%v", gotExtra, err)
	}

	// 越界路径（.. 与绝对路径）必须被拒绝。
	if _, err := h.ReadSkill("p-skill", "guide", "../guide/SKILL.md"); !errors.Is(err, ErrSkillPathEscape) {
		t.Fatalf("parent traversal err = %v, want ErrSkillPathEscape", err)
	}
	if _, err := h.ReadSkill("p-skill", "guide", "/etc/passwd"); !errors.Is(err, ErrSkillPathEscape) {
		t.Fatalf("absolute path err = %v, want ErrSkillPathEscape", err)
	}

	// 安装后在技能目录内放置逃逸符号链接：ReadSkill 仍必须拒绝。
	escapeLink := filepath.Join(skillDir, "escape.md")
	if err := os.Symlink(outsideFile, escapeLink); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := h.ReadSkill("p-skill", "guide", "escape.md"); !errors.Is(err, ErrSkillPathEscape) {
		t.Fatalf("symlink escape err = %v, want ErrSkillPathEscape", err)
	}

	// 超过 256 KiB 的文件必须返回 ErrSkillTooLarge。
	if _, err := h.ReadSkill("p-skill", "guide", "huge.txt"); !errors.Is(err, ErrSkillTooLarge) {
		t.Fatalf("oversized skill file err = %v, want ErrSkillTooLarge", err)
	}

	// 二进制文件不得当成文本返回。
	if _, err := h.ReadSkill("p-skill", "guide", "bin.dat"); err == nil {
		t.Fatal("expected error when reading binary file as skill text")
	}

	// 不存在的技能返回 ErrSkillNotFound。
	if _, err := h.ReadSkill("p-skill", "missing-skill", ""); !errors.Is(err, ErrSkillNotFound) {
		t.Fatalf("missing skill err = %v, want ErrSkillNotFound", err)
	}
}
