package bot

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Keep every vhost/profile field, including limits and future API extensions.
type telemtWebVhost map[string]json.RawMessage

func (v telemtWebVhost) text(key string) string {
	var s string
	_ = json.Unmarshal(v[key], &s)
	return s
}

func (v telemtWebVhost) hosts() []string {
	var hosts []string
	_ = json.Unmarshal(v["hosts"], &hosts)
	if host := v.text("host"); host != "" {
		hosts = append(hosts, host)
	}
	return hosts
}

func (v telemtWebVhost) key() string {
	// Profiles may change between opening a menu and pressing a button. The
	// endpoint identity must remain stable, even when vhosts are reordered.
	b, _ := json.Marshal([]any{v.hosts(), v.text("base_path"), v.text("public_addr")})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:4])
}

func (v telemtWebVhost) profiles() ([]map[string]json.RawMessage, error) {
	var profiles []map[string]json.RawMessage
	if raw := v["profiles"]; len(raw) != 0 {
		if err := json.Unmarshal(raw, &profiles); err != nil {
			return nil, err
		}
	}
	return profiles, nil
}

func profileText(p map[string]json.RawMessage, key string) string {
	var s string
	_ = json.Unmarshal(p[key], &s)
	return s
}

func (v telemtWebVhost) modeFor(name string) (string, bool) {
	profiles, _ := v.profiles()
	for _, p := range profiles {
		if profileText(p, "user") == name {
			return profileText(p, "secret_mode"), true
		}
	}
	return "", false
}

type telemtWebConfig struct {
	Enabled bool             `json:"enabled"`
	Vhosts  []telemtWebVhost `json:"vhosts"`
}

func (c *telemtClient) webConfig() (telemtWebConfig, string, error) {
	var config struct {
		Web telemtWebConfig `json:"web"`
	}
	revision, err := c.doRevision(http.MethodGet, "/config", nil, &config, "")
	return config.Web, revision, err
}

func (c *telemtClient) setWebProfile(name, key string, enabled bool) error {
	config, revision, err := c.webConfig()
	if err != nil {
		return err
	}
	if !config.Enabled {
		return userErrorf("WEB-вход telemt выключен; настройте listener и web.enabled на сервере")
	}
	if revision == "" {
		return fmt.Errorf("telemt не вернул revision: безопасное изменение WEB невозможно")
	}
	index := -1
	for i, v := range config.Vhosts {
		if v.key() == key {
			if index >= 0 {
				return userErrorf("неоднозначный WEB-вход; обнови список")
			}
			index = i
		}
	}
	if index < 0 {
		return userErrorf("WEB-вход изменился; открой настройки заново")
	}
	v := config.Vhosts[index]
	profiles, err := v.profiles()
	if err != nil {
		return err
	}
	_, exists := v.modeFor(name)
	if exists == enabled {
		return nil
	}
	if enabled {
		user, _ := json.Marshal(name)
		profiles = append(profiles, map[string]json.RawMessage{"user": user, "secret_mode": json.RawMessage(`"dd"`)})
	} else {
		kept := []map[string]json.RawMessage{}
		for _, p := range profiles {
			if profileText(p, "user") != name {
				kept = append(kept, p)
			}
		}
		profiles = kept
	}
	v["profiles"], err = json.Marshal(profiles)
	if err != nil {
		return err
	}
	// The array is replaced atomically; If-Match protects concurrent panel edits.
	return c.patchWebVhosts(config.Vhosts, revision)
}

func (c *telemtClient) patchWebVhosts(vhosts []telemtWebVhost, revision string) error {
	_, err := c.doRevision(http.MethodPatch, "/config", map[string]any{"web": map[string]any{"vhosts": vhosts}}, nil, revision)
	return err
}

// Recover the existing 16-byte user secret from native links; never rotate a
// secret just to create a WEB link. No credentials are persisted by the bot.
func (u telemtUser) webSecret() ([]byte, error) {
	links := append([]string{}, u.Links.Classic...)
	links = append(links, u.Links.Secure...)
	links = append(links, u.Links.TLS...)
	for _, d := range u.Links.TLSDomains {
		links = append(links, d.Link)
	}
	for _, link := range links {
		parsed, err := url.Parse(link)
		if err != nil {
			continue
		}
		secret := parsed.Query().Get("secret")
		if len(secret) >= 34 && (strings.HasPrefix(secret, "dd") || strings.HasPrefix(secret, "ee")) {
			secret = secret[2:34]
		}
		if len(secret) != 32 {
			continue
		}
		decoded, err := hex.DecodeString(secret)
		if err == nil {
			return decoded, nil
		}
	}
	return nil, userErrorf("не удалось получить текущий секрет из ссылок telemt; проверьте general.links и доступные режимы")
}

type telemtWebProxyLink struct{ Endpoint, Link string }

func (config telemtWebConfig) linksFor(u telemtUser) ([]telemtWebProxyLink, error) {
	if !config.Enabled {
		return nil, userErrorf("WEB-вход telemt выключен")
	}
	var links []telemtWebProxyLink
	var secret []byte
	for _, v := range config.Vhosts {
		mode, ok := v.modeFor(u.Username)
		if !ok {
			continue
		}
		if mode != "plain" && mode != "dd" {
			return nil, userErrorf("неподдерживаемый режим WEB-секрета: %s", mode)
		}
		if secret == nil {
			var err error
			secret, err = u.webSecret()
			if err != nil {
				return nil, err
			}
		}
		clientSecret := append([]byte{}, secret...)
		if mode == "dd" {
			clientSecret = append([]byte{0xdd}, clientSecret...)
		}
		for _, host := range v.hosts() {
			if strings.ContainsAny(host, "*/:?#@ ") || host == "" {
				continue
			}
			endpoint := host
			encodedSecret := hex.EncodeToString(clientSecret)
			if base := v.text("base_path"); base != "" {
				endpoint += "/" + base
				encodedSecret = base64.RawURLEncoding.EncodeToString(append([]byte{0x70}, clientSecret...))
			}
			query := url.Values{"server": {endpoint}, "secret": {encodedSecret}}
			links = append(links, telemtWebProxyLink{Endpoint: endpoint, Link: "tg://webproxy?" + query.Encode()})
		}
	}
	if len(links) == 0 {
		return nil, userErrorf("для этого пользователя нет WEB-профиля с точным доменом; попроси Admin включить WEB")
	}
	return links, nil
}
