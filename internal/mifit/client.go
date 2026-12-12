package mifit

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// 小米健康云接口基址（中国大陆为 hlth.io.mi.com，其它地区加地区前缀）。
const (
	baseHostCN   = "https://hlth.io.mi.com"
	apiFitnessBy = "/app/v1/data/get_fitness_data_by_time"
	apiSportBy   = "/app/v1/data/get_sport_records_by_time"
	userAgent    = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

var (
	ErrAuthRequired = errors.New("登录态已失效，需要重新扫码")
	// ErrAuthExpired 账号彻底失效：小米返回 code=70016。
	// 与「票据过期但还能用 passToken 续期」不同，这种情况连续期都换不出
	// 新票据，只能重新扫码。两者必须分开，否则一次断网就会被误判成过期。
	ErrAuthExpired = errors.New("账号登录已过期（code=70016），需要重新扫码")
	ErrRateLimited = errors.New("请求过于频繁，已被小米云端限流")
)

// IsAuthExpired 判断错误是否代表账号彻底失效（code=70016）。
func IsAuthExpired(err error) bool { return errors.Is(err, ErrAuthExpired) }

// IsAuthError 判断错误是否属于鉴权类（票据失效或账号过期）。
func IsAuthError(err error) bool {
	return errors.Is(err, ErrAuthRequired) || errors.Is(err, ErrAuthExpired)
}

// IsNetworkError 判断错误是否属于网络 / 超时类。
// 这类错误只说明「连不上」，不能拿来判定账号过期：断一次网就把账号
// 标记成过期，会让用户白白重扫一次码。
func IsNetworkError(err error) bool {
	if err == nil {
		return false
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return true
	}
	msg := err.Error()
	for _, k := range []string{
		"网络请求失败", "timeout", "i/o timeout", "connection refused",
		"connection reset", "no such host", "TLS handshake", "EOF",
	} {
		if strings.Contains(msg, k) {
			return true
		}
	}
	return false
}

type apiError struct {
	Code    int
	Message string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("小米云返回错误(%d): %s", e.Code, e.Message)
}

// Session 保存一次登录后的凭据与签名上下文。
type Session struct {
	UserID    string
	CUserID   string // 账号服务下发的 cUserId，serviceLogin 换票时必需
	PassToken string
	Ssecurity []byte
	Region    string

	mu      sync.Mutex
	cookies string
	http    *http.Client
}

func newHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("重定向次数过多")
			}
			return nil
		},
	}
}

func NewSession(userID, cuserID, passToken string, ssecurity []byte, cookies, region string) *Session {
	if region == "" {
		region = "cn"
	}
	return &Session{
		UserID:    userID,
		CUserID:   cuserID,
		PassToken: passToken,
		Ssecurity: ssecurity,
		Region:    region,
		cookies:   cookies,
		http:      newHTTPClient(),
	}
}

func (s *Session) Cookies() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cookies
}

func (s *Session) SetCookies(c string) {
	s.mu.Lock()
	s.cookies = c
	s.mu.Unlock()
}

func (s *Session) snapshot() (userID, cuserID, passToken string, ssecurity []byte, cookies, region string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	userID = s.UserID
	cuserID = s.CUserID
	passToken = s.PassToken
	if len(s.Ssecurity) > 0 {
		ssecurity = append([]byte(nil), s.Ssecurity...)
	}
	cookies = s.cookies
	region = s.Region
	return
}

func validRegion(r string) bool {
	if r == "" {
		return false
	}
	for i := 0; i < len(r); i++ {
		c := r[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
			return false
		}
	}
	return true
}

func (s *Session) BaseURL() string {
	s.mu.Lock()
	region := strings.ToLower(strings.TrimSpace(s.Region))
	s.mu.Unlock()
	if region == "" || region == "cn" || !validRegion(region) {
		return baseHostCN
	}
	return "https://" + region + ".hlth.io.mi.com"
}

// buildForm 按小米的加密协议构造表单：data / rc4_hash__ / signature / _nonce。
func buildForm(apiPath, dataJSON string, ssecurity []byte) (url.Values, error) {
	nonce, err := genNonce()
	if err != nil {
		return nil, err
	}
	sn := deriveSignedNonce(ssecurity, nonce)

	// 1) 明文签名（只含 data）
	hashPlain := signRequest("POST", apiPath, [][2]string{{"data", dataJSON}}, sn)

	// 2) 分别用 RC4 加密（每个参数都使用全新、已丢弃 1024 字节的密钥流）
	encData := b64Std(rc4Crypt(sn, []byte(dataJSON)))
	encHash := b64Std(rc4Crypt(sn, []byte(hashPlain)))

	// 3) 密文签名
	sig := signRequest("POST", apiPath, [][2]string{
		{"data", encData},
		{"rc4_hash__", encHash},
	}, sn)

	form := url.Values{}
	form.Set("data", encData)
	form.Set("rc4_hash__", encHash)
	form.Set("signature", sig)
	form.Set("_nonce", b64Std(nonce))
	return form, nil
}

// decryptResponse 解密云端响应（base64 -> RC4）。
func decryptResponse(body []byte, ssecurity []byte, nonce []byte) ([]byte, error) {
	raw, err := decodeB64(string(body))
	if err != nil {
		return nil, err
	}
	sn := deriveSignedNonce(ssecurity, nonce)
	return rc4Crypt(sn, raw), nil
}

type apiEnvelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Result  json.RawMessage `json:"result"`
}

// Post 调用一次加密接口，返回 result 段。
func (s *Session) Post(apiPath string, payload any, onRetry func(string)) (json.RawMessage, error) {
	dataBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	dataJSON := string(dataBytes)

	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		_, _, _, ssecurity, cookies, _ := s.snapshot()
		if len(ssecurity) == 0 {
			return nil, ErrAuthRequired
		}
		form, err := buildForm(apiPath, dataJSON, ssecurity)
		if err != nil {
			return nil, err
		}
		nonceB64 := form.Get("_nonce")
		nonce, err := decodeB64(nonceB64)
		if err != nil {
			return nil, err
		}

		req, err := http.NewRequest(http.MethodPost, s.BaseURL()+apiPath, strings.NewReader(form.Encode()))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("User-Agent", userAgent)
		req.Header.Set("Accept", "*/*")
		if cookies != "" {
			req.Header.Set("Cookie", cookies)
		}

		resp, err := s.http.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("网络请求失败: %w", err)
			if onRetry != nil {
				onRetry(lastErr.Error())
			}
			time.Sleep(time.Duration(800*(attempt+1)) * time.Millisecond)
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()

		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, ErrAuthRequired
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			lastErr = ErrRateLimited
			time.Sleep(time.Duration(2*(attempt+1)) * time.Second)
			continue
		}
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("HTTP %d: %s", resp.StatusCode, snippet(body))
			time.Sleep(time.Duration(800*(attempt+1)) * time.Millisecond)
			continue
		}

		plain, err := decryptResponse(body, ssecurity, nonce)
		if err != nil {
			// 极少数情况云端直接回明文 JSON
			if json.Valid(body) {
				plain = body
			} else {
				lastErr = fmt.Errorf("响应解密失败: %w", err)
				time.Sleep(time.Duration(800*(attempt+1)) * time.Millisecond)
				continue
			}
		}

		var env apiEnvelope
		if err := json.Unmarshal(plain, &env); err != nil {
			lastErr = fmt.Errorf("响应解析失败: %s", snippet(plain))
			time.Sleep(time.Duration(800*(attempt+1)) * time.Millisecond)
			continue
		}
		if env.Code != 0 {
			switch env.Code {
			case 70016:
				// 账号彻底失效：passToken 也换不出新票据，只能重新扫码。
				// 以前这里落到默认分支变成普通业务错误，界面于是显示「已登录」，
				// 同步时才连续报同一个错 —— 这就是「假登录」状态。
				return nil, ErrAuthExpired
			case 401, 403, -6, -10001:
				return nil, ErrAuthRequired
			case 429, -20001:
				lastErr = ErrRateLimited
				time.Sleep(time.Duration(2*(attempt+1)) * time.Second)
				continue
			}
			msg := env.Message
			if msg == "" {
				msg = "未知错误"
			}
			return nil, &apiError{Code: env.Code, Message: msg}
		}
		if len(env.Result) == 0 {
			return json.RawMessage("{}"), nil
		}
		return env.Result, nil
	}
	if lastErr == nil {
		lastErr = errors.New("请求失败")
	}
	return nil, lastErr
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	r := []rune(s)
	if len(r) > 180 {
		return string(r[:180]) + "…"
	}
	return s
}
