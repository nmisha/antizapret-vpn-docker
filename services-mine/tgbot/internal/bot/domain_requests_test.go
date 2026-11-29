package bot

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func requestTestContexts(t *testing.T) (*Ctx, *Ctx, *Ctx, *fakeTelegram) {
	t.Helper()
	bot, ft := newFakeTelegram(t)
	users := newTestUsersStore(t, `[{"telegram_id":100,"name":"alice","roles":[]},{"telegram_id":200,"name":"admin","roles":["Admin"]},{"telegram_id":300,"name":"other","roles":["Admin"]},{"telegram_id":400,"name":"disabled","roles":["Admin"],"disabled":true}]`)
	store := NewStore(filepath.Join(t.TempDir(), "include-hosts-custom.txt"))
	t.Setenv("DOMAINS_WORLD_FILE", store.Path)
	t.Setenv("USERS_FILE", users.Path)
	makeCtx := func(id int64) *Ctx {
		u, _, err := users.GetByID(id)
		if err != nil {
			t.Fatal(err)
		}
		return &Ctx{Bot: bot, ChatID: id, TgID: id, IsPrivate: true, User: u, UsersStore: users, Domains: store}
	}
	t.Cleanup(func() {
		for _, id := range []int64{100, 200, 300} {
			clearConv(id, id)
		}
	})
	return makeCtx(100), makeCtx(200), makeCtx(300), ft
}
func onlyRequest(t *testing.T, ctx *Ctx) domainRequest {
	t.Helper()
	requests, err := loadDomainRequests(ctx)
	if err != nil || len(requests) != 1 {
		t.Fatalf("requests: %+v %v", requests, err)
	}
	return requests[0]
}

func TestDomainRequestFarWorkflow(t *testing.T) {
	user, admin, other, ft := requestTestContexts(t)
	handleDomainRequestInput(user, "", "far")
	st, ok := getConv(100, 100)
	if !ok || st.Mode != ConvDomainRequestInput {
		t.Fatal("no input dialog")
	}
	handleConversationStateIfAny(user, "https://Example.com:443/path?x=1", "", "")
	r := onlyRequest(t, user)
	if r.Domain != "example.com" || r.Status != "pending" || r.UserID != 100 || len(r.Cards) != 2 {
		t.Fatalf("wrong request: %+v", r)
	}
	if ft.sentTo("400") {
		t.Fatal("disabled admin notified")
	}
	// Requests survive a fresh users store instance and duplicate input is suppressed.
	user.UsersStore = NewUsersStore(user.UsersStore.Path)
	handleDomainRequestInput(user, "example.com", "far")
	onlyRequest(t, user)
	handleDomainRequestCallback(user, "accept:"+r.ID)
	if onlyRequest(t, user).Status != "pending" {
		t.Fatal("user accepted own request")
	}
	// Multiple admins accepting in parallel cause a single terminal decision.
	var wg sync.WaitGroup
	for _, ctx := range []*Ctx{admin, other} {
		wg.Add(1)
		go func(ctx *Ctx) { defer wg.Done(); decideDomainRequest(ctx, r.ID, "accept", "") }(ctx)
	}
	wg.Wait()
	r = onlyRequest(t, user)
	if r.Status != "accepted" || r.AdminID == 0 || r.DecidedAt == nil {
		t.Fatal("decision missing")
	}
	domains, err := user.Domains.List("alice")
	if err != nil || len(domains) != 1 || domains[0] != "example.com" {
		t.Fatalf("FAR domain not applied: %v %v", domains, err)
	}
	decideDomainRequest(other, r.ID, "reject", "")
	if onlyRequest(t, user).Status != "accepted" {
		t.Fatal("terminal decision overwritten")
	}
	ft.mu.Lock()
	defer ft.mu.Unlock()
	userResults := 0
	for i, text := range ft.texts {
		if ft.sends[i] == "sendMessage:100" && strings.Contains(text, "одобрена") {
			userResults++
		}
	}
	if userResults != 0 {
		t.Fatalf("user got %d decisions", userResults)
	}
}

func TestDomainRequestReplyAndCancel(t *testing.T) {
	user, admin, other, ft := requestTestContexts(t)
	handleDomainRequestInput(user, "example.com", "far")
	r := onlyRequest(t, user)
	handleDomainRequestCallback(admin, "reject_reply:"+r.ID)
	if onlyRequest(t, user).Status != "pending" {
		t.Fatal("decision applied before response")
	}
	resetPrivateFlowsOnCommand(admin, "/cancel", "/cancel")
	if onlyRequest(t, user).Status != "pending" {
		t.Fatal("cancel changed request")
	}
	handleDomainRequestCallback(admin, "reject_reply:"+r.ID)
	handleConversationStateIfAny(admin, "Домен уже доступен напрямую.", "", "")
	r = onlyRequest(t, user)
	if r.Status != "rejected" || r.Reply != "Домен уже доступен напрямую." {
		t.Fatal("reply not persisted")
	}
	ft.mu.Lock()
	responses := 0
	for i, text := range ft.texts {
		if ft.sends[i] == "sendMessage:100" && strings.Contains(text, "Ответ администратора: Домен уже доступен напрямую.") {
			responses++
		}
	}
	ft.mu.Unlock()
	if responses != 1 {
		t.Fatal("reject+reply did not notify exactly once")
	}
	if _, err := os.Stat(user.Domains.Path); !os.IsNotExist(err) {
		t.Fatal("rejection modified FAR file")
	}
	handleDomainRequestCallback(other, "accept_reply:"+r.ID)
	if _, ok := getConv(300, 300); ok || !strings.Contains(ft.lastText(), "уже обработана") {
		t.Fatal("stale reply dialog started")
	}
}

func TestDomainRequestPlainRejectionIsSilent(t *testing.T) {
	user, admin, _, ft := requestTestContexts(t)
	handleDomainRequestInput(user, "example.com", "far")
	r := onlyRequest(t, user)
	ft.mu.Lock()
	before := len(ft.sends)
	ft.mu.Unlock()
	decideDomainRequest(admin, r.ID, "reject", "")
	ft.mu.Lock()
	defer ft.mu.Unlock()
	for _, sent := range ft.sends[before:] {
		if sent == "sendMessage:100" {
			t.Fatal("plain rejection notified requester")
		}
	}
}

func TestDomainRequestAllowApproval(t *testing.T) {
	user, admin, _, ft := requestTestContexts(t)
	rules := []string{"||manual.example^"}
	writes := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/control/filtering/status":
			json.NewEncoder(w).Encode(map[string]any{"user_rules": rules})
		case "/control/filtering/set_rules":
			writes++
			var body struct {
				Rules []string `json:"rules"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			rules = body.Rules
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	endpoint, _ := url.Parse(srv.URL)
	for key, value := range map[string]string{"AGH_HOST": endpoint.Hostname(), "AGH_PORT": endpoint.Port(), "AGH_LOGIN": "admin", "AGH_PASSWORD": "secret", "AGH_SCHEME": "http"} {
		t.Setenv(key, value)
	}
	handleDomainRequestInput(user, "https://пример.рф/page", "allow")
	r := onlyRequest(t, user)
	handleDomainRequestCallback(admin, "accept_reply:"+r.ID)
	handleConversationStateIfAny(admin, "Разрешил.", "", "")
	if onlyRequest(t, user).Status != "accepted" || writes != 1 {
		t.Fatal("approval did not apply")
	}
	d, err := parseAghAllowRules(rules)
	if err != nil || len(d.Sections) != 1 || d.Sections[0].ID != 100 || d.Sections[0].Domains[0] != "xn--e1afmkfd.xn--p1ai" {
		t.Fatalf("wrong AdGuard ownership: %+v %v", d, err)
	}
	ft.mu.Lock()
	defer ft.mu.Unlock()
	responses := 0
	for i, text := range ft.texts {
		if ft.sends[i] == "sendMessage:100" && strings.Contains(text, "Ответ администратора: Разрешил.") {
			responses++
		}
	}
	if responses != 1 {
		t.Fatal("accept+reply did not notify exactly once")
	}
}

func TestDomainRequestFailureAndLimits(t *testing.T) {
	user, admin, _, _ := requestTestContexts(t)
	handleDomainRequestInput(user, "bad$rule", "far")
	requests, _ := loadDomainRequests(user)
	if len(requests) != 0 {
		t.Fatal("invalid domain accepted")
	}
	handleDomainRequestInput(user, "example.com", "far")
	r := onlyRequest(t, user)
	// Failure before backend application leaves a retryable state, not a false success.
	t.Setenv("DOMAINS_WORLD_FILE", filepath.Join(t.TempDir(), "missing-directory", "domains.txt"))
	decideDomainRequest(admin, r.ID, "accept", "Сохрани этот ответ")
	if onlyRequest(t, user).Status != "applying" {
		t.Fatal("failed write reported success")
	}
	decideDomainRequest(admin, r.ID, "reject", "")
	if onlyRequest(t, user).Status != "applying" {
		t.Fatal("ambiguous acceptance rejected")
	}
	t.Setenv("DOMAINS_WORLD_FILE", user.Domains.Path)
	decideDomainRequest(admin, r.ID, "accept", "")
	if got := onlyRequest(t, user); got.Status != "accepted" || got.Reply != "Сохрани этот ответ" {
		t.Fatal("retry failed or lost response")
	}
	for _, domain := range []string{"one.example", "two.example", "three.example", "four.example", "five.example", "six.example"} {
		handleDomainRequestInput(user, domain, "far")
	}
	requests, _ = loadDomainRequests(user)
	if len(requests) != 6 {
		t.Fatalf("pending limit failed: %d", len(requests))
	}
}

func TestDomainRequestSeparateFarFile(t *testing.T) {
	user, admin, _, _ := requestTestContexts(t)
	farPath := filepath.Join(t.TempDir(), "world-domains.txt")
	t.Setenv("DOMAINS_WORLD_FILE", farPath)
	handleDomainRequestInput(user, "example.com", "far")
	r := onlyRequest(t, user)
	decideDomainRequest(admin, r.ID, "accept", "")
	if onlyRequest(t, user).Status != "accepted" {
		t.Fatal("separate FAR file failed")
	}
	domains, err := NewStore(farPath).List("alice")
	if err != nil || len(domains) != 1 {
		t.Fatal("wrong FAR file")
	}
	if _, err = os.Stat(user.Domains.Path); !os.IsNotExist(err) {
		t.Fatal("changed local domain file")
	}
}
