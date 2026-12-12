package mifit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// 小米账号扫码登录相关端点（与开源实现保持一致）。
const (
	loginURLEndpoint = "https://account.xiaomi.com/longPolling/loginUrl"
	serviceLoginURL  = "https://account.xiaomi.com/pass/serviceLogin"
	loginPrefix      = "&&&START&&&"
	loginSID         = "miothealth"
	// 米健康走 sts-hlth 域（见 ref_repo/mihealth-api/login.py）；
	// 用 sts.api.io.mi.com 会被账号服务判 10025「Callback连接不合法」。
	stsCallback = "https://sts-hlth.io.mi.com/healthapp/sts"
)

// QRStatus 扫码会话状态。
type QRStatus string

const (
	QRWaiting   QRStatus = "waiting"
	QRScanned   QRStatus = "scanned"
	QRConfirmed QRStatus = "confirmed"
	QRExpired   QRStatus = "expired"
	QRFailed    QRStatus = "failed"
)

// QRLoginSession 一次扫码登录会话。
type QRLoginSession struct {
	mu       sync.Mutex
	status   QRStatus
	message  string
	png      []byte
	loginURL string
	lpURL    string
	userID   string
	cUserID  string
	passTok  string
	expireAt time.Time
	cancel   context.CancelFunc
}

func (q *QRLoginSession) snapshot() (QRStatus, string, string, string, string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.status, q.message, q.userID, q.passTok, q.loginURL
}

func (q *QRLoginSession) set(s QRStatus, msg string) {
	q.mu.Lock()
	q.status = s
	if msg != "" {
		q.message = msg
	}
	q.mu.Unlock()
}

func (q *QRLoginSession) confirmed(id, cuserID, token string) {
	q.mu.Lock()
	q.status = QRConfirmed
	q.message = "已在手机端确认登录"
	q.userID = id
	q.cUserID = cuserID
	q.passTok = token
	q.mu.Unlock()
}

// StartQRLogin 请求小米生成登录二维码，并在后台持续长轮询扫码结果。
func StartQRLogin(region string) (*QRLoginSession, error) {
	client := &http.Client{Timeout: 20 * time.Second}

	// 小米对 sid 与 callback 的组合有校验，这里按实测可用的组合依次尝试。
	attempts := []map[string]string{
		// 正式组合：sid=miothealth + qs + 米健康 STS 回调（实测返回 code=0）
		{"_qrsize": "480", "qs": "?sid=" + loginSID + "&_json=true", "callback": stsCallback,
			"_hasLogo": "false", "sid": loginSID, "serviceParam": "", "_locale": "zh_CN"},
		// 兜底：不带 qs/callback（少数时段账号服务只接受裸参数）
		{"_qrsize": "480", "sid": loginSID, "_locale": "zh_CN"},
	}

	var (
		payload map[string]any
		lastErr error
	)
	for _, extra := range attempts {
		q := url.Values{}
		for k, v := range extra {
			q.Set(k, v)
		}
		q.Set("_dc", fmt.Sprintf("%d", time.Now().UnixMilli()))

		req, err := http.NewRequest(http.MethodGet, loginURLEndpoint+"?"+q.Encode(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", userAgent)
		req.Header.Set("Accept", "*/*")

		resp, err := client.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("请求登录服务失败: %w", err)
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()

		p, perr := parseLoginPayload(body)
		if perr != nil {
			lastErr = fmt.Errorf("登录服务响应异常: %w", perr)
			continue
		}
		if nilString(p["qr"]) == "" || nilString(p["lp"]) == "" {
			desc := nilString(p["desc"])
			if desc == "" {
				desc = nilString(p["description"])
			}
			lastErr = fmt.Errorf("登录服务未返回二维码（%s）", desc)
			continue
		}
		payload = p
		break
	}
	if payload == nil {
		if lastErr == nil {
			lastErr = errors.New("登录服务未返回二维码")
		}
		return nil, lastErr
	}

	qrURL := nilString(payload["qr"])
	lpURL := nilString(payload["lp"])
	if err := assertXiaomiURL(qrURL); err != nil {
		return nil, err
	}
	if err := assertXiaomiURL(lpURL); err != nil {
		return nil, err
	}

	// 拉取二维码图片（PNG）
	pngResp, err := client.Get(qrURL)
	if err != nil {
		return nil, fmt.Errorf("下载二维码图片失败: %w", err)
	}
	png, _ := io.ReadAll(io.LimitReader(pngResp.Body, 4<<20))
	pngResp.Body.Close()
	if len(png) == 0 {
		return nil, errors.New("二维码图片为空")
	}

	timeout := 300
	if v := parseIntLoose(payload["timeout"]); v > 0 {
		timeout = v
	}
	loginURL, _ := payload["loginUrl"].(string)

	ctx, cancel := context.WithCancel(context.Background())
	sess := &QRLoginSession{
		status:   QRWaiting,
		message:  "等待手机扫码",
		png:      png,
		loginURL: loginURL,
		lpURL:    lpURL,
		expireAt: time.Now().Add(time.Duration(timeout) * time.Second),
		cancel:   cancel,
	}
	go sess.pollLoop(ctx, timeout)
	return sess, nil
}

func (q *QRLoginSession) pollLoop(ctx context.Context, timeout int) {
	// 长轮询客户端单独设置较长的读超时：未扫码时请求会被云端挂起。
	client := &http.Client{Timeout: 70 * time.Second}
	deadline := time.Now().Add(time.Duration(timeout) * time.Second)

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		if time.Now().After(deadline) {
			q.set(QRExpired, "二维码已过期，请重新生成")
			return
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, q.lpURL, nil)
		if err != nil {
			q.set(QRFailed, "轮询请求构造失败")
			return
		}
		req.Header.Set("User-Agent", userAgent)
		req.Header.Set("Accept", "*/*")

		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			// 长轮询超时属于正常情况，继续下一轮
			time.Sleep(1200 * time.Millisecond)
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()

		payload, perr := parseLoginPayload(body)
		if perr == nil {
			uid := nilString(payload["userId"])
			cuid := nilString(payload["cUserId"])
			token := nilString(payload["passToken"])
			if uid != "" && token != "" {
				q.confirmed(uid, cuid, token)
				return
			}
			if uid != "" || nilString(payload["qrScan"]) != "" {
				q.set(QRScanned, "已扫码，请在手机上点击确认")
			}
		}

		if time.Now().After(deadline) {
			q.set(QRExpired, "二维码已过期，请重新生成")
			return
		}
		time.Sleep(1200 * time.Millisecond)
	}
}

func nilString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String() // 原样输出，绝不经过 float64
	case bool:
		if x {
			return "true"
		}
		return "false"
	default:
		return fmt.Sprintf("%v", x)
	}
}

// Stop 结束后台轮询。
func (q *QRLoginSession) Stop() {
	if q != nil && q.cancel != nil {
		q.cancel()
	}
}

// State 返回当前状态快照。
func (q *QRLoginSession) State() (QRStatus, string, string, string) {
	s, msg, uid, _, loginURL := q.snapshot()
	return s, msg, uid, loginURL
}

// PNG 返回二维码图片字节。
func (q *QRLoginSession) PNG() []byte { return q.png }

// PNGDataURI 返回可直接放进 img src 的 data URI。
func (q *QRLoginSession) PNGDataURI() string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(q.png)
}

// Credentials 返回扫码确认后拿到的账号凭据。
func (q *QRLoginSession) Credentials() (string, string, string, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.userID, q.cUserID, q.passTok, q.passTok != ""
}

func parseLoginPayload(body []byte) (map[string]any, error) {
	text := strings.TrimPrefix(strings.TrimSpace(string(body)), loginPrefix)
	out := map[string]any{}
	dec := json.NewDecoder(strings.NewReader(strings.TrimSpace(text)))
	// 小米把 userId / cUserId 这类 10 位整数放在 JSON 数字里。默认解成 float64 后
	// 再 fmt.Sprintf("%v") 会变成 1e+09，写进 cookie 就是错的 userId，
	// 换来的是 code=70016「登录验证失败」。必须保留原始字面量。
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("非 JSON 响应: %s", snippet(body))
	}
	return out, nil
}

// parseIntLoose 兼容小米把数字写成字符串（如 "timeout":"300"）的情况。
func parseIntLoose(v any) int {
	switch x := v.(type) {
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return int(n)
		}
		if f, err := x.Float64(); err == nil {
			return int(f)
		}
	case float64:
		return int(x)
	case string:
		var n int
		if _, err := fmt.Sscanf(strings.TrimSpace(x), "%d", &n); err == nil {
			return n
		}
	}
	return 0
}

func assertXiaomiURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("小米返回了无效的登录地址")
	}
	host := strings.ToLower(u.Hostname())
	if u.Scheme != "https" ||
		!(host == "xiaomi.com" || strings.HasSuffix(host, ".xiaomi.com") ||
			host == "io.mi.com" || strings.HasSuffix(host, ".io.mi.com")) {
		return errors.New("小米返回了非白名单的登录地址")
	}
	return nil
}

// ExchangeCredentials 用 passToken 换取 ssecurity 与 serviceToken（登录态）。
// AuthError 换票 / 验票失败。Msg 只写真实原因（失败阶段、HTTP 状态码、
// 小米返回的 code 与 desc），不发散的「登录已过期，请重新扫码」这类空话；
// 错误类别通过 Unwrap 暴露，errors.Is 仍能区分「可续期」与「彻底过期」。
type AuthError struct {
	Stage string // 失败阶段，如 "serviceLogin" / "STS"
	Msg   string
	Base  error
}

func (e *AuthError) Error() string { return e.Msg }
func (e *AuthError) Unwrap() error { return e.Base }

// authStage 构造带阶段的换票错误。
func authStage(stage string, base error, format string, args ...any) error {
	return &AuthError{Stage: stage, Msg: fmt.Sprintf(format, args...), Base: base}
}

func ExchangeCredentials(userID, cUserID, passToken, region string) (*Session, error) {
	if userID == "" || passToken == "" {
		return nil, ErrAuthRequired
	}
	noRedirect := &http.Client{
		Timeout: 25 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// 1) serviceLogin：拿到 ssecurity 与 STS 地址
	sl := serviceLoginURL + "?_json=true&sid=" + loginSID + "&_locale=zh_CN"
	req, err := http.NewRequest(http.MethodGet, sl, nil)
	if err != nil {
		return nil, err
	}
	jar := map[string]string{"userId": userID, "passToken": passToken}
	if cUserID != "" {
		jar["cUserId"] = cUserID
	}
	req.Header.Set("Cookie", cookieHeader(jar))
	req.Header.Set("User-Agent", userAgent)

	resp, err := noRedirect.Do(req)
	if err != nil {
		return nil, authStage("serviceLogin", ErrAuthRequired,
			"换票失败[1/2 serviceLogin]：请求未发出（%v）", err)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	mergeSetCookies(jar, resp)
	resp.Body.Close()

	payload, err := parseLoginPayload(body)
	if err != nil {
		return nil, authStage("serviceLogin", err,
			"换票失败[1/2 serviceLogin]：HTTP %d，响应不是 JSON（%s）",
			resp.StatusCode, snippet(body))
	}
	if code := parseIntLoose(payload["code"]); code != 0 {
		desc := nilString(payload["desc"])
		if desc == "" {
			desc = nilString(payload["description"])
		}
		if desc == "" {
			desc = "服务端未给出描述"
		}
		base := ErrAuthRequired
		if code == 70016 {
			base = ErrAuthExpired
		}
		return nil, authStage("serviceLogin", base,
			"换票失败[1/2 serviceLogin]：HTTP %d，服务端返回 code=%d（%s）",
			resp.StatusCode, code, desc)
	}
	ssecurityStr := nilString(payload["ssecurity"])
	location := nilString(payload["location"])
	if v := nilString(payload["passToken"]); v != "" {
		jar["passToken"] = v
	}
	if v := nilString(payload["userId"]); v != "" {
		jar["userId"] = v
	}
	if v := nilString(payload["cUserId"]); v != "" {
		jar["cUserId"] = v
	}
	newPass, newUser := jar["passToken"], jar["userId"]
	if ssecurityStr == "" {
		return nil, authStage("serviceLogin", ErrAuthRequired,
			"换票失败[1/2 serviceLogin]：HTTP %d，code=0 但响应里没有 ssecurity",
			resp.StatusCode)
	}
	if location == "" {
		return nil, authStage("serviceLogin", ErrAuthRequired,
			"换票失败[1/2 serviceLogin]：HTTP %d，code=0 但响应里没有 STS location",
			resp.StatusCode)
	}
	ssecurity, err := base64.StdEncoding.DecodeString(ssecurityStr)
	if err != nil {
		return nil, errors.New("ssecurity 解码失败")
	}
	if err := assertXiaomiURL(location); err != nil {
		return nil, err
	}

	// 2) STS：换 serviceToken（302 响应头里的 Set-Cookie）
	req2, err := http.NewRequest(http.MethodGet, location, nil)
	if err != nil {
		return nil, authStage("STS", err, "换票失败[2/2 STS]：STS 地址不合法")
	}
	req2.Header.Set("Cookie", cookieHeader(jar))
	req2.Header.Set("User-Agent", userAgent)

	resp2, err := noRedirect.Do(req2)
	if err != nil {
		return nil, authStage("STS", ErrAuthRequired,
			"换票失败[2/2 STS]：请求未发出（%v）", err)
	}
	io.Copy(io.Discard, resp2.Body)
	mergeSetCookies(jar, resp2)
	resp2.Body.Close()

	svcCookie := jar["serviceToken"]
	if svcCookie == "" {
		// serviceToken 拿不到，之后的业务接口必然 401/70016。这里必须报出真实
		// 阶段与状态码，不能糊成一句「登录已过期，请重新扫码」。
		return nil, authStage("STS", ErrAuthRequired,
			"换票失败[2/2 STS]：HTTP %d，Set-Cookie 未下发 serviceToken",
			resp2.StatusCode)
	}
	sess := NewSession(newUser, jar["cUserId"], newPass, ssecurity, cookieHeader(jar), region)
	return sess, nil
}

func cookieHeader(jar map[string]string) string {
	keys := make([]string, 0, len(jar))
	for k := range jar {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+jar[k])
	}
	return strings.Join(parts, "; ")
}

func mergeSetCookies(jar map[string]string, resp *http.Response) {
	if resp == nil {
		return
	}
	for _, sc := range resp.Header.Values("Set-Cookie") {
		part := strings.TrimSpace(strings.SplitN(sc, ";", 2)[0])
		if part == "" {
			continue
		}
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 || kv[0] == "" {
			continue
		}
		jar[kv[0]] = kv[1]
	}
}

// Refresh 用本地保存的 passToken 静默续期登录态（更新 ssecurity 与 serviceToken cookie）。
func (s *Session) Refresh() error {
	userID, cuserID, passToken, _, _, region := s.snapshot()
	fresh, err := ExchangeCredentials(userID, cuserID, passToken, region)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.PassToken = fresh.PassToken
	s.CUserID = fresh.CUserID
	s.Ssecurity = fresh.Ssecurity
	s.cookies = fresh.Cookies()
	s.mu.Unlock()
	return nil
}

// ValidateTicket 静默校验当前票据是否还有效。
//
// 流程：先用最小窗口探一次云端；只有探到鉴权类错误才用本地 passToken 续期一次，
// 续期后再探一次。三种结果要分清：
//   - nil            票据有效（必要时已静默续期成功）
//   - ErrAuthExpired 账号彻底失效，passToken 也换不出票据，只能重新扫码
//   - 其它错误        网络 / 服务异常，调用方应保留本地登录态，不要标记过期
func (s *Session) ValidateTicket() error {
	end := time.Now().Unix()
	start := end - 36*3600
	_, err := s.FetchFitnessKey("steps", start, end, nil)
	if err == nil {
		return nil
	}
	if !IsAuthError(err) {
		return err
	}
	// 票据类错误：先用本地 passToken 续一次
	if rerr := s.Refresh(); rerr != nil {
		if IsAuthError(rerr) {
			return ErrAuthExpired
		}
		return rerr
	}
	_, err2 := s.FetchFitnessKey("steps", start, end, nil)
	if err2 == nil {
		return nil
	}
	if IsAuthError(err2) {
		return ErrAuthExpired
	}
	return err2
}
