package tests

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Stephen2974/relay-switch/internal/control"
	"github.com/Stephen2974/relay-switch/internal/testssh"
)

// Every path below belongs to a temporary local or SSH home. Keep failure
// reports to paths, never the file contents or fixture credentials.
type snapshot map[string]string

func (s snapshot) write(t *testing.T, home string) {
	t.Helper()
	for name, contents := range s {
		path := filepath.Join(home, name)
		require(t, os.MkdirAll(filepath.Dir(path), 0700))
		require(t, os.WriteFile(path, []byte(contents), 0600))
	}
}

func readText(t *testing.T, home, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, name))
	require(t, err)
	return string(data)
}

func (s snapshot) verify(t *testing.T, home string) {
	t.Helper()
	for name, expected := range s {
		if readText(t, home, name) != expected {
			t.Fatalf("unexpected change to %s", name)
		}
	}
}

// Assemble one preset from three different sources, then use it on a second
// SSH host. All management calls go through the desktop JSON boundary.
func TestCrossWorkspacePresetAfterRestart(t *testing.T) {
	const (
		codex  = ".codex/config.toml"
		login  = ".codex/auth.json"
		claude = ".claude/settings.json"
		env    = ".gemini/.env"
		gemini = ".gemini/settings.json"
	)
	dir, home := t.TempDir(), t.TempDir()
	source, target := testssh.New(t), testssh.New(t)
	password, apiKey, geminiKey, localLogin, remoteLogin := rand.Text(), rand.Text(), rand.Text(), rand.Text(), rand.Text()
	local := snapshot{
		codex:  "# 本机模型\r\nmodel = 'local-codex'\r\nmodel_reasoning_effort = 'high'\r\n",
		login:  `{"access_token":"` + localLogin + `"}`,
		claude: `{"model":"old","env":{"LOCAL_ONLY":"local"}}`,
	}
	imported := snapshot{
		env:    "# SSH export\nGEMINI_API_KEY='" + geminiKey + "'\nGEMINI_MODEL=gemini-flash\n",
		gemini: `{"model":{"name":"gemini-flash"},"ui":{"theme":"source"}}`,
	}
	before := snapshot{
		codex:  "# keep this\nmodel = 'target-codex'\n",
		login:  `{"access_token":"` + remoteLogin + `"}`,
		claude: `{"env":{"TARGET_ONLY":"preserve"},"permissions":{"deny":["Bash(*)"]}}`,
		env:    "GEMINI_MODEL=target-gemini\r\n",
		gemini: `{"ui":{"theme":"target"}}`,
	}
	local.write(t, home)
	imported.write(t, source.Home)
	before.write(t, target.Home)
	api := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("configuration changes must not make provider requests")
	}))
	t.Cleanup(api.Close)
	d := &desktop{home: home, secrets: []string{password, apiKey, geminiKey, localLogin, remoteLogin, source.Server.Password, target.Server.Password}}
	open := func() {
		d.service = control.New(dir, home, 0)
		d.ok(t, "unlock", object{"password": password})
	}
	t.Cleanup(func() { d.service.Close() })
	open()
	localID := d.ok(t, "state", nil).Workspace.ID
	captured := d.ok(t, "profiles/capture", object{"serverId": localID, "agent": "codex", "name": "本机 Codex"}).ID
	provider := d.ok(t, "providers/save", object{"name": "test", "protocol": "anthropic", "baseUrl": api.URL, "apiKey": apiKey}).ID
	quick := d.ok(t, "preview", object{"serverId": localID, "quick": object{"agent": "claude", "providerId": provider, "model": "claude-test"}})
	if !quick.Created || quick.CreatedRoute || quick.QuickSafe {
		t.Fatal("first direct model pick should create a profile and require review")
	}
	local.verify(t, home)
	d.ok(t, "switch", object{"previewId": quick.PreviewID})
	claudeID := d.ok(t, "state", nil).Workspace.Agents["claude"].ProfileID
	if claudeID == "" {
		t.Fatal("quick pick did not save its profile")
	}
	local[claude] = readText(t, home, claude)

	connect := func(f *testssh.Fixture, name string) string {
		t.Helper()
		server := f.Server
		server.ID, server.Name = "", name
		id := d.ok(t, "servers/save", server).ID
		d.ok(t, "workspaces/connect", object{"serverId": id})
		return id
	}
	sourceID := connect(source, "source")
	importID := d.ok(t, "profiles/capture", object{"serverId": sourceID, "agent": "gemini", "name": "SSH Gemini"}).ID
	preset := d.ok(t, "presets/save", object{"name": "开发", "picks": object{"codex": captured, "claude": claudeID, "gemini": importID}}).ID
	// Edits to the source host after capture must leave the saved copy intact.
	afterCapture := snapshot{gemini: `{"ui":{"theme":"new source"}}`, env: imported[env]}
	afterCapture.write(t, source.Home)
	targetID := connect(target, "target")
	selection := object{"serverId": targetID, "presetId": preset}
	plan := d.ok(t, "preview", selection)
	if plan.QuickSafe || len(plan.Files) != 4 {
		t.Fatal("unexpected preset preview")
	}
	for _, file := range plan.Files {
		if file.Path == login || !file.Changed {
			t.Fatal("unexpected login or unchanged file in preset")
		}
	}
	// Editing the secondary Gemini file invalidates the entire plan.
	before[gemini] = `{"ui":{"theme":"external-before-confirm"}}`
	snapshot{gemini: before[gemini]}.write(t, target.Home)
	d.call(t, "switch", object{"previewId": plan.PreviewID}, 409)
	before.verify(t, target.Home)
	if len(d.ok(t, "state", nil).History) != 1 {
		t.Fatal("refused switch created history")
	}
	plan = d.ok(t, "preview", selection)
	d.ok(t, "switch", object{"previewId": plan.PreviewID})

	applied := snapshot{codex: local[codex], login: before[login], gemini: imported[gemini], env: imported[env], claude: readText(t, target.Home, claude)}
	var settings struct {
		Env         map[string]string
		Permissions struct{ Deny []string }
	}
	require(t, json.Unmarshal([]byte(applied[claude]), &settings))
	if settings.Env["ANTHROPIC_API_KEY"] != apiKey || settings.Env["ANTHROPIC_MODEL"] != "claude-test" ||
		settings.Env["TARGET_ONLY"] != "preserve" || settings.Env["LOCAL_ONLY"] != "" ||
		len(settings.Permissions.Deny) != 1 || settings.Permissions.Deny[0] != "Bash(*)" {
		t.Fatal("preset copied local settings instead of merging target settings")
	}
	applied.verify(t, target.Home)
	local.verify(t, home)
	afterCapture.verify(t, source.Home)

	// Close and reopen the real vault. SSH file management must wait for a
	// deliberate reconnect, while the local binding remains visible.
	d.service.Close()
	vault := readText(t, dir, "relay.vault")
	for _, value := range d.secrets {
		if strings.Contains(vault, value) {
			t.Fatal("plaintext fixture credential in vault")
		}
	}
	open()
	state := d.ok(t, "state", nil)
	if !state.Workspace.Local || state.Workspace.ID != localID || state.Workspace.Agents["claude"].ProfileID != claudeID ||
		len(state.History) != 4 || len(state.Servers) != 2 || state.Servers[0].Connected || state.Servers[1].Connected {
		t.Fatal("workspace or history did not survive restart")
	}
	d.ok(t, "workspaces/connect", object{"serverId": targetID})
	state = d.ok(t, "state", nil)
	for agent, id := range map[string]string{"codex": captured, "claude": claudeID, "gemini": importID} {
		entry := state.Workspace.Agents[agent]
		if entry.ProfileID != id || entry.Modified || !entry.Valid {
			t.Fatalf("lost %s binding after reconnect", agent)
		}
	}
	batch := state.History[0].BatchID
	seen := map[string]bool{}
	for _, entry := range state.History[:3] {
		if batch == "" || entry.BatchID != batch || !entry.CanRollback || entry.ServerID != targetID ||
			entry.Action != "deploy" || seen[entry.Agent] {
			t.Fatal("incomplete remote batch after restart")
		}
		seen[entry.Agent] = true
	}
	undo := object{"id": state.History[0].ID, "all": true}
	// Lose the underlying TCP connection without a workspace command.
	// An offline rollback must never redirect to the local machine.
	target.Disconnect()
	deadline := time.Now().Add(5 * time.Second)
	for {
		workspace := d.ok(t, "state", nil).Workspace
		if workspace.Local || workspace.ID != targetID {
			t.Fatal("lost remote workspace on disconnect")
		}
		if !workspace.Online {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("SSH disconnect not detected")
		}
		time.Sleep(10 * time.Millisecond)
	}
	d.call(t, "rollback", undo, 409)
	local.verify(t, home)
	applied.verify(t, target.Home)
	d.ok(t, "workspaces/connect", object{"serverId": targetID})
	// A login refresh is unrelated. A manual edit to the managed settings
	// must block rollback for all members until the user reconciles it.
	freshLogin := rand.Text()
	d.secrets = append(d.secrets, freshLogin)
	before[login] = `{"access_token":"` + freshLogin + `"}`
	applied[login] = before[login]
	applied[gemini] = `{"ui":{"theme":"manual"}}`
	snapshot{login: applied[login], gemini: applied[gemini]}.write(t, target.Home)
	d.ok(t, "inspect", object{"serverId": targetID})
	agents := d.ok(t, "state", nil).Workspace.Agents
	if !agents["gemini"].Modified || agents["codex"].Modified {
		t.Fatal("drift attributed to the wrong files")
	}
	d.call(t, "rollback", undo, 409)
	applied.verify(t, target.Home)
	snapshot{gemini: imported[gemini]}.write(t, target.Home)
	d.ok(t, "rollback", undo)
	before.verify(t, target.Home)
	local.verify(t, home)
	afterCapture.verify(t, source.Home)
}
