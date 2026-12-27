package server

import (
	"os/exec"
	"testing"
)

func TestStoredCredentials(t *testing.T) {
	old := credentialTarget
	credentialTarget = "naver-mail-mcp-test"
	defer func() { credentialTarget = old }()
	t.Setenv("NAVER_EMAIL_ADDRESS", "")
	t.Setenv("NAVER_EMAIL_PASSWORD", "")
	if _, _, err := credentials(); err == nil {
		t.Fatal("credentials without a store")
	}
	if out, err := exec.Command("cmdkey", "/generic:"+credentialTarget, "/user:dummy@example.test", "/pass:dummy-Secret1").CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	defer exec.Command("cmdkey", "/delete:"+credentialTarget).Run()
	if user, password, err := credentials(); err != nil || user != "dummy@example.test" || password != "dummy-Secret1" {
		t.Fatal(user, len(password), err)
	}
	t.Setenv("NAVER_EMAIL_ADDRESS", "other@example.test")
	if _, _, err := credentials(); err == nil {
		t.Fatal("used another account's password")
	}
}
