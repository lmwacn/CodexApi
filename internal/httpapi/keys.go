package httpapi

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"strings"
)

type Keyring struct {
	keys map[[sha256.Size]byte]string
}

var keyIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

func LoadKeys(legacyToken, filename string) (Keyring, error) {
	keys := make(map[string]string)
	if filename != "" {
		content, err := os.ReadFile(filename)
		if err != nil {
			return Keyring{}, err
		}
		if err := json.Unmarshal(content, &keys); err != nil || keys == nil {
			return Keyring{}, errors.New("CODEX_API_KEYS_FILE 需要是 Key ID 到 token 的 JSON 对象")
		}
	}
	if legacyToken != "" {
		if other, ok := keys["default"]; ok && other != legacyToken {
			return Keyring{}, errors.New("Key ID default 与 CODEX_API_TOKEN 冲突")
		}
		keys["default"] = legacyToken
	}
	result := Keyring{keys: make(map[[sha256.Size]byte]string, len(keys))}
	for id, token := range keys {
		if !keyIDPattern.MatchString(id) {
			return Keyring{}, errors.New("Key ID 需要包含 1 到 64 个英文字母、数字、点、下划线或横线")
		}
		if token == "" || len(strings.Fields(token)) != 1 || strings.TrimSpace(token) != token {
			return Keyring{}, fmt.Errorf("Key %q 的 token 不能为空或包含空白", id)
		}
		hash := sha256.Sum256([]byte(token))
		if _, exists := result.keys[hash]; exists {
			return Keyring{}, errors.New("不同 Key ID 不能使用相同 token")
		}
		result.keys[hash] = id
	}
	if len(result.keys) == 0 {
		return Keyring{}, errors.New("请配置 CODEX_API_TOKEN 或 CODEX_API_KEYS_FILE")
	}
	return result, nil
}

func (keys Keyring) authorize(r *http.Request) (string, bool) {
	digest, ok := bearerHash(r)
	if !ok {
		return "", false
	}
	id, ok := keys.keys[digest]
	return id, ok
}

func bearerHash(r *http.Request) ([sha256.Size]byte, bool) {
	headers := r.Header.Values("Authorization")
	if len(headers) != 1 {
		return [sha256.Size]byte{}, false
	}
	scheme, token, ok := strings.Cut(headers[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return [sha256.Size]byte{}, false
	}
	return sha256.Sum256([]byte(token)), true
}

func TrustedProxies(value string) ([]netip.Prefix, error) {
	if value == "" {
		return nil, nil
	}
	var prefixes []netip.Prefix
	for _, cidr := range strings.Split(value, ",") {
		prefix, err := netip.ParsePrefix(strings.TrimSpace(cidr))
		if err != nil {
			return nil, fmt.Errorf("CODEX_TRUSTED_PROXY_CIDRS 包含无效 CIDR %q", cidr)
		}
		prefixes = append(prefixes, prefix.Masked())
	}
	return prefixes, nil
}

func requestIPs(r *http.Request, proxies []netip.Prefix) (client, peer string) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	address, err := netip.ParseAddr(host)
	if err != nil {
		return "", ""
	}
	address = address.Unmap()
	peer = address.String()
	trusted := func(addr netip.Addr) bool {
		for _, prefix := range proxies {
			if prefix.Contains(addr) {
				return true
			}
		}
		return false
	}
	if !trusted(address) {
		return peer, peer
	}

	// 从离服务最近的一跳开始，剥离可信代理，首个非可信地址就是可归属的来源。
	chain := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(chain) - 1; i >= 0; i-- {
		ip, err := netip.ParseAddr(strings.TrimSpace(chain[i]))
		if err != nil {
			return peer, peer
		}
		address = ip.Unmap()
		if !trusted(address) {
			break
		}
	}
	return address.String(), peer
}
