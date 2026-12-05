package mifit

// 小米账号资料（昵称 + 头像）的获取、缓存与离线兜底。
//
// 头像必须在本地留一份、并以 data URI 交给前端：WebView2 里直接引用本地文件
// （file:// 或绝对路径）会被拦截，只有 data: 才是稳定可用的。
//
// 接口来源：反查 mi_health.apk（classes11.dex）里的字符串
//   https://api.account.xiaomi.com/pass/usersCard?ids=%s
// 注意域名是 api.account.xiaomi.com，写成 account.xiaomi.com 会得到 404 登录页。

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png" // 头像偶尔是 png，注册解码器
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"syncapp/internal/pathx"
)

const (
	usersCardEndpoint = "https://api.account.xiaomi.com/pass/usersCard?ids="
	avatarFileName    = "user_avatar.jpg"
	avatarMaxSide     = 512
	securePrefix      = "&&&START&&&"
)

// Profile 账号资料。Avatar 是 data:image/jpeg;base64,... 字符串。
type Profile struct {
	UserID    string `json:"user_id"`
	Nickname  string `json:"nickname"`
	AvatarURL string `json:"avatar_url"`
	Avatar    string `json:"avatar"`
	Source    string `json:"source"` // online / cache / localdb
	HasAvatar bool   `json:"has_avatar"`
}

// AvatarPath 返回本地头像文件路径（exe 同级）。
// AvatarPath 本地头像缓存：%LocalAppData%\MiHealthOffline\config\user_avatar.jpg
func AvatarPath() string { return pathx.AvatarFile() }

// HasCachedAvatar 判断本地是否已有头像文件。
func HasCachedAvatar() bool {
	st, err := os.Stat(AvatarPath())
	return err == nil && st.Size() > 0
}

// usersCardResp 是接口的真实结构：
//
//	{"result":"ok","code":0,"data":{"list":[{miliaoNick,miliaoIcon,aliasNick,userId}]}}
//
// 同名字段在不同账号下可能缺省，因此先按结构解，再退回递归找键。
type usersCardResp struct {
	Code   int    `json:"code"`
	Result string `json:"result"`
	Data   struct {
		List []struct {
			UserID        json.Number `json:"userId"`
			MiliaoNick    string      `json:"miliaoNick"`
			AliasNick     string      `json:"aliasNick"`
			MiliaoIcon    string      `json:"miliaoIcon"`
			MiliaoIconOrg string      `json:"miliaoIconOrig"`
		} `json:"list"`
	} `json:"data"`
}

// FetchUsersCard 拉取账号卡片，返回昵称与头像地址。
// 优先 miliaoNick / miliaoIconOrig，缺省再退到 aliasNick / miliaoIcon。
func FetchUsersCard(userID string) (nick, iconURL string, err error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return "", "", errors.New("缺少账号 ID")
	}

	client := &http.Client{Timeout: 12 * time.Second}
	req, err := http.NewRequest(http.MethodGet, usersCardEndpoint+url.QueryEscape(userID), nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Referer", "https://account.xiaomi.com/")

	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("请求账号资料失败: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("账号资料 HTTP %d", resp.StatusCode)
	}
	return parseUsersCard(body)
}

// parseUsersCard 解析 usersCard 响应体（单独抽出来，便于离线用例覆盖）。
func parseUsersCard(body []byte) (nick, iconURL string, err error) {
	text := strings.TrimSpace(string(body))
	// 小米部分账号接口带 &&&START&&& 安全前缀，不剥掉就反序列化必然失败
	text = strings.TrimPrefix(text, securePrefix)
	if !strings.HasPrefix(text, "{") && strings.HasPrefix(text, "&&&") {
		if i := strings.Index(text, "{"); i >= 0 {
			text = text[i:]
		}
	}

	var parsed usersCardResp
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		return "", "", fmt.Errorf("账号资料解析失败: %w", err)
	}
	if parsed.Code != 0 {
		return "", "", fmt.Errorf("账号资料返回 code=%d", parsed.Code)
	}
	if n := len(parsed.Data.List); n > 0 {
		it := parsed.Data.List[0]
		nick = strings.TrimSpace(it.MiliaoNick)
		if nick == "" {
			nick = strings.TrimSpace(it.AliasNick)
		}
		iconURL = strings.TrimSpace(it.MiliaoIconOrg)
		if iconURL == "" {
			iconURL = strings.TrimSpace(it.MiliaoIcon)
		}
	}
	if nick != "" && iconURL != "" {
		return nick, iconURL, nil
	}

	// 结构变了也能兜住：在整棵 JSON 里按关键字找
	nick2, icon2 := digProfileKeys([]byte(text))
	if nick == "" {
		nick = nick2
	}
	if iconURL == "" {
		iconURL = icon2
	}
	if nick == "" && iconURL == "" {
		return "", "", errors.New("账号资料里没有昵称与头像字段")
	}
	return nick, iconURL, nil
}

// digProfileKeys 递归找 miliaoNick / aliasNick / miliaoIcon 之类的键。
func digProfileKeys(raw []byte) (string, string) {
	var root any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil {
		return "", ""
	}
	var nick, icon string
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			get := func(k string) string {
				if s, ok := t[k].(string); ok {
					return strings.TrimSpace(s)
				}
				return ""
			}
			if nick == "" {
				nick = get("miliaoNick")
				if nick == "" {
					nick = get("aliasNick")
				}
			}
			if icon == "" {
				icon = get("miliaoIconOrig")
				if icon == "" {
					icon = get("miliaoIcon")
				}
			}
			for _, child := range t {
				walk(child)
			}
		case []any:
			for _, child := range t {
				walk(child)
			}
		}
	}
	walk(root)
	return nick, icon
}

// allowedImageHost 只允许小米自家的图片 CDN，避免被资料接口里的任意 URL 牵走。
func allowedImageHost(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	for _, suffix := range []string{".mi-img.com", ".xiaomi.com", ".mi.com", ".io.mi.com"} {
		if strings.HasSuffix(h, suffix) {
			return true
		}
	}
	return h == "mi-img.com" || h == "mi.com"
}

// DownloadAvatar 拉取头像并落盘为 exe 同级的 user_avatar.jpg。
// 统一转成 JPEG 并缩到 512 以内：既保证浏览器能解，又让 base64 不至于太大。
func DownloadAvatar(rawURL string) (int, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return 0, errors.New("头像地址为空")
	}
	if !allowedImageHost(rawURL) {
		return 0, fmt.Errorf("头像地址不在小米域名白名单内: %s", rawURL)
	}
	client := &http.Client{Timeout: 20 * time.Second}
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "image/*")
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("下载头像失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("下载头像 HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return 0, err
	}
	if len(raw) == 0 {
		return 0, errors.New("头像内容为空")
	}
	return len(raw), writeAvatar(raw)
}

// writeAvatar 归一化为 JPEG 后原子写入。
func writeAvatar(raw []byte) error {
	out := raw
	if img, _, err := image.Decode(bytes.NewReader(raw)); err == nil {
		img = shrink(img, avatarMaxSide)
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 88}); err == nil {
			out = buf.Bytes()
		}
	}
	path := AvatarPath()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, out, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// shrink 面积平均缩小到 maxSide 以内；原图更小则原样返回（不放大）。
func shrink(src image.Image, maxSide int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return src
	}
	if w <= maxSide && h <= maxSide {
		return src
	}
	scale := float64(maxSide) / float64(w)
	if float64(maxSide)/float64(h) < scale {
		scale = float64(maxSide) / float64(h)
	}
	nw := int(float64(w)*scale + 0.5)
	nh := int(float64(h)*scale + 0.5)
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		y0 := b.Min.Y + y*h/nh
		y1 := b.Min.Y + (y+1)*h/nh
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < nw; x++ {
			x0 := b.Min.X + x*w/nw
			x1 := b.Min.X + (x+1)*w/nw
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var r, g, bl, a, n uint32
			for yy := y0; yy < y1; yy++ {
				for xx := x0; xx < x1; xx++ {
					cr, cg, cb, ca := src.At(xx, yy).RGBA()
					r += cr
					g += cg
					bl += cb
					a += ca
					n++
				}
			}
			dst.SetRGBA(x, y, color.RGBA{
				R: uint8((r / n) >> 8), G: uint8((g / n) >> 8),
				B: uint8((bl / n) >> 8), A: uint8((a / n) >> 8),
			})
		}
	}
	return dst
}

// AvatarDataURI 读取本地头像并编码成 data URI；文件不存在返回空串。
func AvatarDataURI() (string, error) {
	raw, err := os.ReadFile(AvatarPath())
	if err != nil {
		return "", err
	}
	if len(raw) == 0 {
		return "", errors.New("头像文件为空")
	}
	mime := "image/jpeg"
	if bytes.HasPrefix(raw, []byte("\x89PNG")) {
		mime = "image/png"
	} else if len(raw) > 12 && string(raw[0:4]) == "RIFF" && string(raw[8:12]) == "WEBP" {
		mime = "image/webp"
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw), nil
}
