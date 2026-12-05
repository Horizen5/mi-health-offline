package mifit

import (
	"os"
	"strings"
	"testing"
)

// 响应结构样本：昵称、userId 与头像路径均为占位值，只保留真实响应的形状。
const usersCardSample = `{"result":"ok","code":0,"data":{"list":[{"miliaoNick":"示例用户","miliaoIcon":"https://cdn.cnbj1.fds.api.mi-img.com/user-avatar/000000000000/000000000000.jpg","aliasNick":"Mi_1000000001","userId":1000000001}]},"description":"成功"}`

func TestParseUsersCard(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		wantNick string
		wantIcon string
	}{
		{"裸 JSON", usersCardSample, "示例用户", "https://cdn.cnbj1.fds.api.mi-img.com/user-avatar/000000000000/000000000000.jpg"},
		{"带 &&&START&&& 前缀", "&&&START&&&" + usersCardSample, "示例用户", "https://cdn.cnbj1.fds.api.mi-img.com/user-avatar/000000000000/000000000000.jpg"},
		{"前缀后带空白", "&&&START&&& \n" + usersCardSample, "示例用户", "https://cdn.cnbj1.fds.api.mi-img.com/user-avatar/000000000000/000000000000.jpg"},
		{"没有 miliaoNick 用 aliasNick", `{"code":0,"data":{"list":[{"aliasNick":"Mi_42","miliaoIcon":"https://i1.mi-img.com/a.jpg"}]}}`, "Mi_42", "https://i1.mi-img.com/a.jpg"},
		{"优先 IconOrig", `{"code":0,"data":{"list":[{"miliaoNick":"A","miliaoIcon":"https://i1.mi-img.com/s.jpg","miliaoIconOrig":"https://i1.mi-img.com/big.jpg"}]}}`, "A", "https://i1.mi-img.com/big.jpg"},
		{"结构变了也能挖出来", `{"code":0,"profile":{"user":{"miliaoNick":"B","miliaoIcon":"https://i1.mi-img.com/b.jpg"}}}`, "B", "https://i1.mi-img.com/b.jpg"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			nick, icon, err := parseUsersCard([]byte(c.body))
			if err != nil {
				t.Fatalf("解析失败: %v", err)
			}
			if nick != c.wantNick || icon != c.wantIcon {
				t.Fatalf("得到 (%q,%q)，期望 (%q,%q)", nick, icon, c.wantNick, c.wantIcon)
			}
		})
	}
}

func TestParseUsersCardEmpty(t *testing.T) {
	if _, _, err := parseUsersCard([]byte(`{"code":0,"data":{"list":[]}}`)); err == nil {
		t.Fatal("空列表应该返回错误")
	}
	if _, _, err := parseUsersCard([]byte(`<html>404</html>`)); err == nil {
		t.Fatal("非 JSON 应该返回错误")
	}
}

func TestAllowedImageHost(t *testing.T) {
	ok := []string{
		"https://cdn.cnbj1.fds.api.mi-img.com/user-avatar/x.jpg",
		"https://i1.mi-img.com/a.jpg",
	}
	for _, u := range ok {
		if !allowedImageHost(u) {
			t.Fatalf("应放行: %s", u)
		}
	}
	bad := []string{
		"http://cdn.cnbj1.fds.api.mi-img.com/x.jpg",
		"https://evil.example.com/x.jpg",
		"https://mi-img.com.evil.io/x.jpg",
		"file:///c:/x.jpg",
	}
	for _, u := range bad {
		if allowedImageHost(u) {
			t.Fatalf("应拦截: %s", u)
		}
	}
}

// 需要真实网络的用例：RUN_LIVE=1 go test ./internal/mifit -run TestLiveUsersCard -v
func TestLiveUsersCard(t *testing.T) {
	if os.Getenv("RUN_LIVE") != "1" {
		t.Skip("需要 RUN_LIVE=1")
	}
	uid := os.Getenv("LIVE_UID")
	if uid == "" {
		t.Skip("需要 LIVE_UID=<你的用户 ID>")
	}
	nick, icon, err := FetchUsersCard(uid)
	if err != nil {
		t.Fatalf("FetchUsersCard 失败: %v", err)
	}
	t.Logf("昵称=%s 头像=%s", nick, icon)
	if nick == "" || !strings.HasPrefix(icon, "https://") {
		t.Fatalf("昵称或头像为空: %q %q", nick, icon)
	}
}
