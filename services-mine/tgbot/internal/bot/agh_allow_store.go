package bot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/idna"
)

const aghAllowBegin = "! BEGIN TGBOT ALLOWLIST"
const aghAllowEnd = "! END TGBOT ALLOWLIST"

var aghRulesMu sync.Mutex

type aghAllowSection struct {
	ID      int64
	Name    string
	Domains []string
}
type aghAllowDocument struct {
	Before, After []string
	Sections      []aghAllowSection
}

// Reject malformed managed blocks rather than discard unfamiliar content.
func parseAghAllowRules(rules []string) (aghAllowDocument, error) {
	d := aghAllowDocument{}
	start, end := -1, -1
	for i, r := range rules {
		if r == aghAllowBegin {
			if start >= 0 {
				return d, fmt.Errorf("повторный блок TGBOT")
			}
			start = i
		}
		if r == aghAllowEnd {
			if end >= 0 {
				return d, fmt.Errorf("повторный конец блока TGBOT")
			}
			end = i
		}
	}
	if start < 0 && end < 0 {
		d.Before = append([]string{}, rules...)
		return d, nil
	}
	if start < 0 || end <= start {
		return d, fmt.Errorf("повреждён блок TGBOT")
	}
	d.Before = append([]string{}, rules[:start]...)
	d.After = append([]string{}, rules[end+1:]...)
	var current *aghAllowSection
	seen := map[int64]bool{}
	for _, r := range rules[start+1 : end] {
		if r == "" {
			continue
		}
		if strings.HasPrefix(r, "! BEGIN USER ") {
			if current != nil {
				return d, fmt.Errorf("вложенная секция пользователя")
			}
			fields := strings.SplitN(strings.TrimPrefix(r, "! BEGIN USER "), " name=", 2)
			id, err := strconv.ParseInt(fields[0], 10, 64)
			if err != nil || id <= 0 || len(fields) != 2 || seen[id] {
				return d, fmt.Errorf("некорректная секция пользователя")
			}
			seen[id] = true
			d.Sections = append(d.Sections, aghAllowSection{ID: id, Name: fields[1]})
			current = &d.Sections[len(d.Sections)-1]
			continue
		}
		if current != nil && r == "! END USER "+strconv.FormatInt(current.ID, 10) {
			current = nil
			continue
		}
		if current == nil || !strings.HasPrefix(r, "@@||") || !strings.HasSuffix(r, "^") {
			return d, fmt.Errorf("неизвестная строка в блоке TGBOT: %s", r)
		}
		domain := strings.TrimSuffix(strings.TrimPrefix(r, "@@||"), "^")
		normalized, err := normalizeAghAllowDomain(domain)
		if err != nil || normalized != domain {
			return d, fmt.Errorf("некорректное исключение TGBOT")
		}
		current.Domains = append(current.Domains, domain)
	}
	if current != nil {
		return d, fmt.Errorf("незакрытая секция пользователя")
	}
	return d, nil
}
func (d aghAllowDocument) rules() []string {
	out := append([]string{}, d.Before...)
	out = append(out, aghAllowBegin)
	sort.Slice(d.Sections, func(i, j int) bool { return d.Sections[i].ID < d.Sections[j].ID })
	for _, s := range d.Sections {
		if len(s.Domains) == 0 {
			continue
		}
		out = append(out, fmt.Sprintf("! BEGIN USER %d name=%s", s.ID, strings.Join(strings.Fields(s.Name), " ")))
		for _, domain := range normalizeList(s.Domains) {
			out = append(out, "@@||"+domain+"^")
		}
		out = append(out, fmt.Sprintf("! END USER %d", s.ID))
	}
	out = append(out, aghAllowEnd)
	return append(out, d.After...)
}
func normalizeAghAllowDomain(raw string) (string, error) {
	// Reject multi-line input before URL normalization can discard any suffix.
	if strings.ContainsAny(strings.TrimSpace(raw), "\r\n\t ") {
		return "", fmt.Errorf("укажи один домен или ссылку без пробелов")
	}
	s, err := idna.Lookup.ToASCII(domainHostInput(raw))
	if err != nil {
		return "", fmt.Errorf("некорректное доменное имя")
	}
	s = strings.ToLower(strings.TrimSuffix(s, "."))
	if strings.ContainsAny(s, "$*|^@/\\:#?! \t\r\n") || net.ParseIP(s) != nil || len(s) > 253 || !reDomain.MatchString(s) {
		return "", fmt.Errorf("укажи доменное имя или ссылку, например https://example.com/")
	}
	return s, nil
}
func (c *aghClient) allowAPI(method, path string, body any, result any) error {
	var data []byte
	var err error
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequest(method, c.baseURL+"/control/"+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.login, c.pass)
	req.Header.Set("Content-Type", "application/json")
	// Interactive operations should not inherit the 15 minute filter-refresh timeout.
	hc := *c.hc
	hc.Timeout = 20 * time.Second
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("AdGuard API: HTTP %d", resp.StatusCode)
	}
	if result != nil {
		return json.Unmarshal(b, result)
	}
	return nil
}
func (c *aghClient) userRules() ([]string, error) {
	var status struct {
		Rules *[]string `json:"user_rules"`
	}
	if err := c.allowAPI(http.MethodGet, "filtering/status", nil, &status); err != nil {
		return nil, err
	}
	if status.Rules == nil {
		return nil, fmt.Errorf("AdGuard не вернул user_rules")
	}
	return *status.Rules, nil
}
func (c *aghClient) changeAllow(id int64, name, domain string, remove bool) (bool, error) {
	aghRulesMu.Lock()
	defer aghRulesMu.Unlock()
	before, err := c.userRules()
	if err != nil {
		return false, err
	}
	d, err := parseAghAllowRules(before)
	if err != nil {
		return false, err
	}
	// ID zero is reserved for an administrator removing a domain from all sections.
	if remove && id == 0 {
		changed := false
		for i := range d.Sections {
			out := []string{}
			for _, v := range d.Sections[i].Domains {
				if v == domain {
					changed = true
				} else {
					out = append(out, v)
				}
			}
			d.Sections[i].Domains = out
		}
		if !changed {
			return false, nil
		}
	} else {
		index := -1
		for i, s := range d.Sections {
			if s.ID == id {
				index = i
				break
			}
		}
		if index < 0 {
			if remove {
				return false, nil
			}
			d.Sections = append(d.Sections, aghAllowSection{ID: id, Name: name})
			index = len(d.Sections) - 1
		}
		s := &d.Sections[index]
		found := false
		for _, v := range s.Domains {
			if v == domain {
				found = true
			}
		}
		if found != remove {
			return false, nil
		}
		if remove {
			out := []string{}
			for _, v := range s.Domains {
				if v != domain {
					out = append(out, v)
				}
			}
			s.Domains = out
		} else {
			s.Name = name
			s.Domains = append(s.Domains, domain)
		}
	}
	after := d.rules()
	// Keep a recoverable local snapshot before replacing the complete remote array.
	dir := filepath.Dir(envTrim("USERS_FILE"))
	if dir == "." {
		dir = "/data"
	}
	snapshot, _ := json.MarshalIndent(before, "", "  ")
	if err = os.WriteFile(filepath.Join(dir, "agh-user-rules-backup.json"), snapshot, 0600); err != nil {
		return false, fmt.Errorf("не удалось сохранить резервную копию: %w", err)
	}
	latest, err := c.userRules()
	if err != nil {
		return false, err
	}
	if !reflect.DeepEqual(before, latest) {
		return false, fmt.Errorf("правила изменились параллельно; повтори команду")
	}
	writeErr := c.allowAPI(http.MethodPost, "filtering/set_rules", map[string]any{"rules": after}, nil)
	actual, readErr := c.userRules()
	if readErr == nil && reflect.DeepEqual(actual, after) {
		return true, nil
	}
	if writeErr != nil {
		return false, fmt.Errorf("результат записи не подтверждён; проверь /agh_allowlist перед повтором: %w", writeErr)
	}
	return false, fmt.Errorf("не удалось подтвердить сохранение правил (проверь /agh_allowlist): %v", readErr)
}
