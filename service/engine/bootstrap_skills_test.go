package engine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckSkillsFolderInstallsAllTemplates(t *testing.T) {
	env := &BootEnv{ConfigFolderPath: t.TempDir()}
	if err := env.checkSkillsFolder(); err != nil {
		t.Fatalf("checkSkillsFolder: %v", err)
	}

	skillsDir := filepath.Join(env.ConfigFolderPath, skillsFolder)
	if env.SkillsFolderPath != skillsDir {
		t.Fatalf("SkillsFolderPath = %q, want %q", env.SkillsFolderPath, skillsDir)
	}
	if _, err := os.Stat(filepath.Join(skillsDir, "pentest-tools", "SKILL.md.template")); err != nil {
		t.Errorf("pentest-tools placeholder missing: %v", err)
	}
}

func TestCheckSkillsFolderExistingIsNoop(t *testing.T) {
	dir := t.TempDir()
	skillsDir := filepath.Join(dir, skillsFolder)
	if err := os.MkdirAll(skillsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	env := &BootEnv{ConfigFolderPath: dir}
	if err := env.checkSkillsFolder(); err != nil {
		t.Fatalf("checkSkillsFolder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(skillsDir, "pentest-tools")); !os.IsNotExist(err) {
		t.Fatalf("existing Skills folder must not be repopulated, stat err = %v", err)
	}
}
