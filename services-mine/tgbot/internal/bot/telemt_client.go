package bot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Client for the telemt (MTProto proxy) control API.
// Docs: https://github.com/telemt/telemt/blob/main/docs/Architecture/API/API.md

var telemtUserNameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

type telemtLinks struct {
	Classic    []string `json:"classic"`
	Secure     []string `json:"secure"`
	TLS        []string `json:"tls"`
	TLSDomains []struct {
		Domain string `json:"domain"`
		Link   string `json:"link"`
	} `json:"tls_domains"`
}

type telemtQuota struct {
	Username       string `json:"username"`
	DataQuotaBytes uint64 `json:"data_quota_bytes"`
	UsedBytes      uint64 `json:"used_bytes"`
	NextReset      *int64 `json:"quota_next_reset_epoch_secs"`
	ScheduleState  string `json:"quota_schedule_state"`
}

type telemtUser struct {
	Quota               *telemtQuota `json:"-"`
	Username            string       `json:"username"`
	Enabled             bool         `json:"enabled"`
	MaxTCPConns         *uint64      `json:"max_tcp_conns"`
	MaxUniqueIPs        *uint64      `json:"max_unique_ips"`
	ExpirationRFC3339   *string      `json:"expiration_rfc3339"`
	DataQuotaBytes      *uint64      `json:"data_quota_bytes"`
	QuotaPeriod         *string      `json:"quota_period"`
	RateLimitUpBps      *uint64      `json:"rate_limit_up_bps"`
	RateLimitDownBps    *uint64      `json:"rate_limit_down_bps"`
	CurrentConnections  uint64       `json:"current_connections"`
	ActiveUniqueIPs     uint64       `json:"active_unique_ips"`
	ActiveUniqueIPsList []string     `json:"active_unique_ips_list"`
	TotalOctets         uint64       `json:"total_octets"`
	Links               telemtLinks  `json:"links"`
}

// TLSLink returns the native tg://proxy fake-TLS link, or "".
func (u telemtUser) TLSLink() string {
	if len(u.Links.TLS) > 0 {
		return u.Links.TLS[0]
	}
	for _, d := range u.Links.TLSDomains {
		if d.Link != "" {
			return d.Link
		}
	}
	return ""
}

type telemtClient struct {
	BaseURL string
	Token   string
	http    *http.Client
}

func newTelemtClientFromEnv() (*telemtClient, error) {
	host := envTrim("TELEMT_HOST")
	if host == "" {
		host = "telemt.antizapret"
	}
	port := envTrim("TELEMT_PORT")
	if port == "" {
		port = "9091"
	}
	token := envTrim("TELEMT_TOKEN")
	if token == "" {
		return nil, fmt.Errorf("Не задан TELEMT_TOKEN (auth_header из config-mine/telemt/config.toml или TELEMT_API_TOKEN сервиса telemt)")
	}
	timeout := 15 * time.Second
	if v := envTrim("TELEMT_TIMEOUT_SECONDS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			timeout = time.Duration(n) * time.Second
		}
	}
	return &telemtClient{
		BaseURL: fmt.Sprintf("http://%s:%s/v1", host, port),
		Token:   token,
		http:    &http.Client{Timeout: timeout},
	}, nil
}

// do sends a request and decodes the "data" field of the response envelope into out (if not nil).
func (c *telemtClient) do(method, path string, body any, out any) error {
	_, err := c.doRevision(method, path, body, out, "")
	return err
}

func (c *telemtClient) doRevision(method, path string, body any, out any, revision string) (string, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return "", err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.BaseURL+path, rd)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", c.Token)
	if revision != "" {
		req.Header.Set("If-Match", revision)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}

	var env struct {
		Revision string          `json:"revision"`
		OK       bool            `json:"ok"`
		Data     json.RawMessage `json:"data"`
		Error    *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return "", fmt.Errorf("telemt API: HTTP %d: %s", resp.StatusCode, truncate(strings.TrimSpace(string(raw)), 500))
	}
	if !env.OK || resp.StatusCode >= 300 {
		e := &telemtAPIError{Status: resp.StatusCode}
		if env.Error != nil {
			e.Code, e.Message = env.Error.Code, env.Error.Message
		}
		return "", e
	}
	if out == nil {
		return env.Revision, nil
	}
	return env.Revision, json.Unmarshal(env.Data, out)
}

// telemtAPIError is an error envelope (or a non-2xx status) returned by the telemt API.
type telemtAPIError struct {
	Status  int
	Code    string
	Message string
}

func (e *telemtAPIError) Error() string {
	if e.Code == "" && e.Message == "" {
		return fmt.Sprintf("telemt API: HTTP %d", e.Status)
	}
	return fmt.Sprintf("telemt API: %s (%s)", e.Message, e.Code)
}

func isTelemtNotFound(err error) bool {
	var e *telemtAPIError
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

func telemtUserPath(name string) string { return "/users/" + url.PathEscape(name) }

func (c *telemtClient) listUsers() ([]telemtUser, error) {
	var out []telemtUser
	err := c.do(http.MethodGet, "/users", nil, &out)
	return out, err
}

func (c *telemtClient) getUser(name string) (telemtUser, error) {
	var out telemtUser
	err := c.do(http.MethodGet, telemtUserPath(name), nil, &out)
	return out, err
}

func (c *telemtClient) createUser(name string) (telemtUser, error) {
	var out struct {
		User telemtUser `json:"user"`
	}
	err := c.do(http.MethodPost, "/users", map[string]any{"username": name}, &out)
	return out.User, err
}

// patchUser applies a JSON Merge Patch; a nil value removes the individual override.
func (c *telemtClient) patchUser(name string, patch map[string]any) (telemtUser, error) {
	var out telemtUser
	err := c.do(http.MethodPatch, telemtUserPath(name), patch, &out)
	return out, err
}

// setEnabled disables (and drops active sessions) or enables the user.
func (c *telemtClient) setEnabled(name string, enabled bool) (telemtUser, error) {
	act := "/disable"
	if enabled {
		act = "/enable"
	}
	var out telemtUser
	err := c.do(http.MethodPost, telemtUserPath(name)+act, nil, &out)
	return out, err
}

// rotateSecret generates a new secret; the old link stops working.
func (c *telemtClient) rotateSecret(name string) (telemtUser, error) {
	var out struct {
		User telemtUser `json:"user"`
	}
	err := c.do(http.MethodPost, telemtUserPath(name)+"/rotate-secret", nil, &out)
	return out.User, err
}

func (c *telemtClient) resetQuota(name string) error {
	return c.do(http.MethodPost, telemtUserPath(name)+"/reset-quota", nil, nil)
}

// telemtWebLink converts tg://proxy?... into https://t.me/proxy?... (clickable in messages and URL buttons).
func telemtWebLink(link string) string {
	if rest, ok := strings.CutPrefix(link, "tg://proxy?"); ok {
		return "https://t.me/proxy?" + rest
	}
	return link
}

// withQuota loads only the selected user's quota into the view. Failure leaves
// the basic card usable and never substitutes total_octets for quota usage.
func (c *telemtClient) withQuota(u telemtUser) telemtUser {
	u.Quota = nil
	if u.DataQuotaBytes == nil {
		return u
	}
	var out struct {
		Users []telemtQuota `json:"users"`
	}
	if err := c.do(http.MethodGet, "/stats/users/quota", nil, &out); err != nil {
		return u
	}
	for _, quota := range out.Users {
		if quota.Username == u.Username {
			u.Quota = &quota
			break
		}
	}
	return u
}
