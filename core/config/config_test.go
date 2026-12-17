package config

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sdslabs/beastv4/core"
	log "github.com/sirupsen/logrus"
	"golang.org/x/crypto/ssh"
)

func TestValidateGitConfig(t *testing.T) {
	httpsRemote := GitRemote{
		Url:        "https://github.com/sdslabs/beast-challenges.git",
		RemoteName: "origin",
		Branch:     "main",
	}
	if err := httpsRemote.ValidateGitConfig(); err != nil {
		t.Fatalf("expected HTTPS remote without ssh_key to validate, got: %v", err)
	}

	sshMissingKey := GitRemote{
		Url:        "git@github.com:sdslabs/beast-challenges.git",
		RemoteName: "origin",
		Branch:     "main",
	}
	if err := sshMissingKey.ValidateGitConfig(); err == nil {
		t.Fatalf("expected SSH remote without ssh_key to fail validation")
	}

	keyPath := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(keyPath, []byte("dummy"), 0600); err != nil {
		t.Fatalf("write temp key: %v", err)
	}
	sshWithKey := GitRemote{
		Url:        "git@github.com:sdslabs/beast-challenges.git",
		RemoteName: "origin",
		Branch:     "main",
		Secret:     keyPath,
	}
	if err := sshWithKey.ValidateGitConfig(); err != nil {
		t.Fatalf("expected SSH remote with existing ssh_key to validate, got: %v", err)
	}

	invalidRemote := GitRemote{
		Url:        "not a valid url",
		RemoteName: "origin",
	}
	if err := invalidRemote.ValidateGitConfig(); err == nil {
		t.Fatalf("expected invalid git url to fail validation")
	}
}

func TestMailConfigApplyEnvOverrides(t *testing.T) {
	t.Setenv("SMTP_FROM", "ctf@example.test")
	t.Setenv("SMTP_PASSWORD", "secret")
	t.Setenv("SMTP_HOST", "localhost")
	t.Setenv("SMTP_PORT", "51025")

	var mail MailConfig
	mail.ApplyEnvOverrides()

	if mail.From != "ctf@example.test" || mail.Password != "secret" || mail.SMTPHost != "localhost" || mail.SMTPPort != "51025" {
		t.Fatalf("unexpected MailConfig after ApplyEnvOverrides: %+v", mail)
	}
}

func TestValidateInstancedComposeSSHContractRequiresPortVariables(t *testing.T) {
	dir := t.TempDir()
	composePath := filepath.Join(dir, "docker-compose.yml")
	if err := os.WriteFile(composePath, []byte("version: '3.8'\nservices:\n  app:\n    image: ubuntu:24.04\n"), 0644); err != nil {
		t.Fatalf("write compose file: %v", err)
	}

	env := ChallengeEnv{
		DockerCompose: "docker-compose.yml",
	}
	if err := env.ValidateInstancedComposeSSHContract(dir); err == nil {
		t.Fatalf("expected error when PortVariables is empty")
	}
}

func TestChallengeEnvPlainStringVarValidation(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, core.DEFAULT_DOCKER_FILE), []byte("FROM ubuntu:24.04\n"), 0644); err != nil {
		t.Fatalf("write Dockerfile: %v", err)
	}

	env := ChallengeEnv{
		Ports:     []uint32{8080},
		DockerCtx: core.DEFAULT_DOCKER_FILE,
		EnvironmentVars: []EnvironmentVar{
			{Key: "FOO", Value: "hello_world"},
			{Key: "EMPTY_VAL_ALLOWED", Value: ""},
		},
	}
	if err := env.ValidateRequiredFields(core.SERVICE_CHALLENGE_TYPE_NAME, dir); err != nil {
		t.Fatalf("expected plain-string EnvironmentVars to validate, got: %v", err)
	}

	invalidEnv := ChallengeEnv{
		Ports:     []uint32{8080},
		DockerCtx: core.DEFAULT_DOCKER_FILE,
		EnvironmentVars: []EnvironmentVar{
			{Key: "", Value: "hello_world"},
		},
	}
	if err := invalidEnv.ValidateRequiredFields(core.SERVICE_CHALLENGE_TYPE_NAME, dir); err == nil {
		t.Fatalf("expected empty env key to fail validation")
	}
}

func TestChallengeEnvRequiresDockerfileOrCompose(t *testing.T) {
	// 1. Missing both Dockerfile and docker_compose should fail for non-static challenges.
	emptyDir := t.TempDir()
	missingBuild := Challenge{
		Metadata: ChallengeMetadata{
			Name:       "no-docker",
			Flag:       "CTF{ok}",
			Type:       core.BARE_CHALLENGE_TYPE_NAME,
			Difficulty: "easy",
		},
		Env: ChallengeEnv{
			Ports: []uint32{9000},
		},
	}
	if err := missingBuild.ValidateRequiredFields(emptyDir); err == nil {
		t.Fatalf("expected validation failure when neither Dockerfile nor docker_compose is provided")
	}

	// 2. Static challenge without Dockerfile or docker_compose should succeed.
	staticChall := Challenge{
		Metadata: ChallengeMetadata{
			Name:       "static-ok",
			Flag:       "CTF{ok}",
			Type:       core.STATIC_CHALLENGE_TYPE_NAME,
			Difficulty: "easy",
		},
	}
	if err := staticChall.ValidateRequiredFields(emptyDir); err != nil {
		t.Fatalf("expected static challenge without Dockerfile to validate, got: %v", err)
	}

	// 3. Challenge with default Dockerfile in challenge root and omitted docker_context should succeed and default DockerCtx.
	defaultDockerDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(defaultDockerDir, core.DEFAULT_DOCKER_FILE), []byte("FROM ubuntu:24.04\n"), 0644); err != nil {
		t.Fatalf("write default Dockerfile: %v", err)
	}
	defaultDockerChall := Challenge{
		Metadata: ChallengeMetadata{
			Name:       "default-dockerfile",
			Flag:       "CTF{ok}",
			Type:       core.SERVICE_CHALLENGE_TYPE_NAME,
			Difficulty: "easy",
		},
		Env: ChallengeEnv{
			Ports: []uint32{9000},
		},
	}
	if err := defaultDockerChall.ValidateRequiredFields(defaultDockerDir); err != nil {
		t.Fatalf("expected default Dockerfile to validate, got: %v", err)
	}
	if defaultDockerChall.Env.DockerCtx != core.DEFAULT_DOCKER_FILE {
		t.Fatalf("expected DockerCtx to default to %q, got %q", core.DEFAULT_DOCKER_FILE, defaultDockerChall.Env.DockerCtx)
	}

	// 4. Custom relative docker_context should validate; missing or escaping paths should fail.
	customDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(customDir, "docker-file"), []byte("FROM ubuntu:24.04\n"), 0644); err != nil {
		t.Fatalf("write custom Dockerfile: %v", err)
	}
	customEnv := ChallengeEnv{
		Ports:     []uint32{9000},
		DockerCtx: "docker-file",
	}
	if err := customEnv.ValidateRequiredFields(core.BARE_CHALLENGE_TYPE_NAME, customDir); err != nil {
		t.Fatalf("expected custom docker_context to validate, got: %v", err)
	}

	for _, badCtx := range []string{"missing-dockerfile", "/etc/passwd", "../outside"} {
		badEnv := ChallengeEnv{
			Ports:     []uint32{9000},
			DockerCtx: badCtx,
		}
		if err := badEnv.ValidateRequiredFields(core.BARE_CHALLENGE_TYPE_NAME, customDir); err == nil {
			t.Fatalf("expected docker_context %q to fail validation", badCtx)
		}
	}

	// 5. Web preset types (web:php:8.2:cli) should no longer be accepted.
	webPreset := Challenge{
		Metadata: ChallengeMetadata{
			Name:       "web-preset",
			Flag:       "CTF{ok}",
			Type:       "web:php:8.2:cli",
			Difficulty: "easy",
		},
		Env: ChallengeEnv{
			Ports:     []uint32{8080},
			DockerCtx: "docker-file",
		},
	}
	if err := webPreset.ValidateRequiredFields(customDir); err == nil {
		t.Fatalf("expected web preset type to fail validation")
	}

	// 6. Plain web challenge with Dockerfile should succeed.
	plainWeb := Challenge{
		Metadata: ChallengeMetadata{
			Name:       "web-plain",
			Flag:       "CTF{ok}",
			Type:       core.WEB_CHALLENGE_TYPE_NAME,
			Difficulty: "easy",
		},
		Env: ChallengeEnv{
			Ports:     []uint32{8080},
			DockerCtx: "docker-file",
		},
	}
	if err := plainWeb.ValidateRequiredFields(customDir); err != nil {
		t.Fatalf("expected plain web challenge with Dockerfile to validate, got: %v", err)
	}
}

func TestInstanceConfigValidatePreservesCustomDefaultExpiration(t *testing.T) {
	ic := InstanceConfig{
		DefaultExpiration: 900,
		MaxExtension:      3600,
	}
	ic.Validate()
	if ic.DefaultExpiration != 900 || ic.MaxExtension != 3600 {
		t.Fatalf("expected DefaultExpiration=900 and MaxExtension=3600 preserved, got %+v", ic)
	}

	icTooSmallMax := InstanceConfig{
		DefaultExpiration: 1800,
		MaxExtension:      600,
	}
	icTooSmallMax.Validate()
	if icTooSmallMax.DefaultExpiration != 1800 || icTooSmallMax.MaxExtension != 1800 {
		t.Fatalf("expected MaxExtension raised to DefaultExpiration (1800), got %+v", icTooSmallMax)
	}
}

func TestValidateConfigUnauthenticatedMailNoFalseWarning(t *testing.T) {
	tmpDir := t.TempDir()
	authKeys := filepath.Join(tmpDir, "authorized_keys")
	scriptsDir := filepath.Join(tmpDir, "scripts")

	var buf bytes.Buffer
	prevOut := log.StandardLogger().Out
	prevLevel := log.GetLevel()
	log.SetOutput(&buf)
	log.SetLevel(log.WarnLevel)
	defer func() {
		log.SetOutput(prevOut)
		log.SetLevel(prevLevel)
	}()

	cfg := BeastConfig{
		AuthorizedKeysFile: authKeys,
		BeastScriptsDir:    scriptsDir,
		JWTSecret:          "test-jwt-secret",
		BeastStaticUrl:     "http://localhost:8080",
		PsqlConf: PsqlConfig{
			User:     "beast",
			Password: "pw",
			Dbname:   "beast",
			Host:     "localhost",
			Port:     "5432",
			SslMode:  "disable",
		},
		RedisConf: RedisConfig{
			Host: "localhost",
			Port: "6379",
		},
		MailConfig: MailConfig{
			From:     "noreply@example.test",
			Password: "",
			SMTPHost: "localhost",
			SMTPPort: "51025",
		},
	}

	if err := cfg.ValidateConfig(); err != nil {
		t.Fatalf("ValidateConfig failed: %v", err)
	}
	if strings.Contains(buf.String(), "Mail configuration not provided") {
		t.Fatalf("unexpected mail warning with From/SMTPHost/SMTPPort set: %s", buf.String())
	}
}

func TestChallengeAssetsAndStaticDirValidation(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "public"), 0755); err != nil {
		t.Fatalf("mkdir public: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "public", "only_public.txt"), []byte("nope"), 0644); err != nil {
		t.Fatalf("write only_public.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "backdoor.png"), []byte("ok"), 0644); err != nil {
		t.Fatalf("write backdoor.png: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "dist"), 0755); err != nil {
		t.Fatalf("mkdir dist: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dist", "bundle.zip"), []byte("zip"), 0644); err != nil {
		t.Fatalf("write bundle.zip: %v", err)
	}

	// Empty static_dir looks in challenge root and succeeds when asset exists there.
	okRoot := Challenge{
		Metadata: ChallengeMetadata{
			Name:   "static-root",
			Flag:   "CTF{ok}",
			Type:   core.STATIC_CHALLENGE_TYPE_NAME,
			Assets: []string{"backdoor.png"},
		},
		Env: ChallengeEnv{
			StaticContentDir: "",
		},
	}
	if err := okRoot.ValidateRequiredFields(dir); err != nil {
		t.Fatalf("expected asset in challenge root to validate, got: %v", err)
	}

	// Empty static_dir must NOT fall back to public/ for asset resolution.
	noPublicFallback := Challenge{
		Metadata: ChallengeMetadata{
			Name:   "static-no-fallback",
			Flag:   "CTF{ok}",
			Type:   core.STATIC_CHALLENGE_TYPE_NAME,
			Assets: []string{"only_public.txt"},
		},
		Env: ChallengeEnv{
			StaticContentDir: "",
		},
	}
	if err := noPublicFallback.ValidateRequiredFields(dir); err == nil {
		t.Fatalf("expected validation failure when asset only exists in public/ with static_dir=\"\"")
	}

	// Non-empty static_dir resolves assets relative to static_dir.
	okCustomDir := Challenge{
		Metadata: ChallengeMetadata{
			Name:   "static-dist",
			Flag:   "CTF{ok}",
			Type:   core.STATIC_CHALLENGE_TYPE_NAME,
			Assets: []string{"bundle.zip"},
		},
		Env: ChallengeEnv{
			StaticContentDir: "dist",
		},
	}
	if err := okCustomDir.ValidateRequiredFields(dir); err != nil {
		t.Fatalf("expected asset in static_dir=\"dist\" to validate, got: %v", err)
	}

	// Escaping static_dir or asset path must fail validation.
	escapingAsset := Challenge{
		Metadata: ChallengeMetadata{
			Name:   "static-escape",
			Flag:   "CTF{ok}",
			Type:   core.STATIC_CHALLENGE_TYPE_NAME,
			Assets: []string{"../backdoor.png"},
		},
		Env: ChallengeEnv{
			StaticContentDir: "dist",
		},
	}
	if err := escapingAsset.ValidateRequiredFields(dir); err == nil {
		t.Fatalf("expected escaping asset path to fail validation")
	}
}

func TestAuthorValidateRequiredFields(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("create ssh public key: %v", err)
	}
	validKey := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))

	validAuthor := Author{
		Email:  "  author@example.com  ",
		SSHKey: "  " + validKey + "\n",
	}
	if err := validAuthor.ValidateRequiredFields(); err != nil {
		t.Fatalf("expected valid author to pass validation, got: %v", err)
	}
	if validAuthor.Name != core.DEFAULT_AUTHOR_NAME {
		t.Fatalf("expected default author name %q, got %q", core.DEFAULT_AUTHOR_NAME, validAuthor.Name)
	}
	if validAuthor.Email != "author@example.com" || validAuthor.SSHKey != validKey {
		t.Fatalf("expected email and ssh_key to be trimmed, got email=%q ssh_key=%q", validAuthor.Email, validAuthor.SSHKey)
	}

	invalidEmail := Author{
		Name:   "Alice",
		Email:  "not-an-email",
		SSHKey: validKey,
	}
	if err := invalidEmail.ValidateRequiredFields(); err == nil {
		t.Fatalf("expected invalid email to fail validation")
	}

	invalidKey := Author{
		Name:   "Alice",
		Email:  "alice@example.com",
		SSHKey: "ssh-rsa AAAAB3NzaC1y",
	}
	if err := invalidKey.ValidateRequiredFields(); err == nil {
		t.Fatalf("expected invalid ssh_key to fail validation")
	}

	multilineKey := Author{
		Name:   "Alice",
		Email:  "alice@example.com",
		SSHKey: validKey + "\n" + validKey,
	}
	if err := multilineKey.ValidateRequiredFields(); err == nil {
		t.Fatalf("expected multiline ssh_key to fail validation")
	}
}

func TestChallengeMetadataValidateRequiredFieldsNameAllowlist(t *testing.T) {
	validNames := []string{
		"pwn1",
		"static-chall",
		"web_php-mysql_01",
		"chall.v2",
		strings.Repeat("a", 64),
	}
	for _, name := range validNames {
		m := ChallengeMetadata{
			Name: name,
			Flag: "CTF{ok}",
			Type: core.STATIC_CHALLENGE_TYPE_NAME,
		}
		if err, _ := m.ValidateRequiredFields(); err != nil {
			t.Fatalf("expected valid challenge name %q to pass, got: %v", name, err)
		}
	}

	invalidNames := []string{
		"",
		`foo";id;#`,
		`foo$(id)`,
		"foo`id`",
		"foo/bar",
		"..",
		"foo..bar",
		"foo bar",
		"foo\tbar",
		"foo\nbar",
		"-leading-dash",
		".leading-dot",
		"_leading-underscore",
		strings.Repeat("a", 65),
	}
	for _, name := range invalidNames {
		m := ChallengeMetadata{
			Name: name,
			Flag: "CTF{ok}",
			Type: core.STATIC_CHALLENGE_TYPE_NAME,
		}
		if err, _ := m.ValidateRequiredFields(); err == nil {
			t.Fatalf("expected invalid challenge name %q to be rejected", name)
		}
	}
}
