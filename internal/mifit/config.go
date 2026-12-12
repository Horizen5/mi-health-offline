package mifit

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"syncapp/internal/pathx"
)

var cfgMu sync.Mutex

const (
	configFileName = "sync_config.json"
	dataDirName    = "synced_data"
	configVersion  = 1
)

// AppDir 返回 exe 所在目录。只用于「从旧位置找回数据」与自检标记，
// 业务数据不再写这里（见 internal/pathx）。
func AppDir() string { return pathx.ExeDir() }

// ConfigPath 账号登录凭证：%LocalAppData%\MiHealthOffline\config\sync_config.json
func ConfigPath() string { return pathx.ConfigFile() }

// DataDir 云端原始同步缓存：...\data\synced_data
func DataDir() string { return pathx.SyncDirOf(pathx.LoadSettings()) }

// DBPath 看板主库：默认 ...\data\health.db，用户在设置里改过目录就用那个。
func DBPath() string { return pathx.ActiveDB() }

// 加密密钥由本机信息派生 —— 目的是避免凭据明文落盘，不属于强加密场景。
func localKey() []byte {
	host, _ := os.Hostname()
	u, _ := user.Current()
	name := ""
	if u != nil {
		name = u.Username
	}
	salt := "MiFitSync::v1::miothealth"
	sum := sha256.Sum256([]byte(salt + "::" + host + "::" + name))
	return sum[:]
}

const dpapiPrefix = "dpapi:"

func encryptSecret(plain []byte) (string, error) {
	if protected, err := dpapiProtect(plain); err == nil {
		return dpapiPrefix + base64.StdEncoding.EncodeToString(protected), nil
	}
	block, err := aes.NewCipher(localKey())
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, plain, nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func decryptSecret(encoded string) ([]byte, error) {
	if strings.HasPrefix(encoded, dpapiPrefix) {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, dpapiPrefix))
		if err != nil {
			return nil, err
		}
		return dpapiUnprotect(raw)
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(localKey())
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(raw) < gcm.NonceSize() {
		return nil, errors.New("凭据数据损坏")
	}
	nonce, cipherText := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	return gcm.Open(nil, nonce, cipherText, nil)
}

func writeConfigAtomic(path string, buf []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "sync_config_*.tmp")
	if err != nil {
		return fmt.Errorf("创建临时配置文件失败: %w", err)
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(buf); err != nil {
		return fmt.Errorf("写入配置文件失败: %w", err)
	}
	if err := f.Chmod(0o600); err != nil {
		_ = err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// StoredConfig 是落盘的配置文件结构（凭据段为密文）。
// Nickname / AvatarURL 是公开信息，明文存放，断网启动时直接拿来显示。
type StoredConfig struct {
	Version   int    `json:"version"`
	UserID    string `json:"user_id"`
	Region    string `json:"region"`
	SavedAt   string `json:"saved_at"`
	Payload   string `json:"payload"`
	Nickname  string `json:"nickname,omitempty"`
	AvatarURL string `json:"avatar_url,omitempty"`
	AvatarAt  string `json:"avatar_saved_at,omitempty"`
	// Expired 账号已过期（小米 code=70016）：需要重新扫码。
	// 持久化下来，重启后状态点仍然是橙红色，不会又装成「已登录」。
	Expired bool `json:"expired,omitempty"`
	// LastError 上一次判为过期时记下的真实失败原因（阶段 + 状态码 + code/desc）。
	// 只用于排查，登录态一旦恢复正常就清空。
	LastError string `json:"last_error,omitempty"`
}

// Secret 是被加密保存的凭据内容。
type Secret struct {
	CUserID      string `json:"cuser_id"`
	PassToken    string `json:"pass_token"`
	Ssecurity    string `json:"ssecurity"`
	Cookies      string `json:"cookies"`
	ServiceToken string `json:"service_token"`
}

// SaveConfig 把会话凭据加密写入 sync_config.json，只关心成功与否。
func SaveConfig(s *Session, serviceToken string) error {
	_, err := SaveConfigEx(s, serviceToken)
	return err
}

// SaveConfigEx 写入登录态，并把落盘后的完整配置返回给调用方。
//
// 一次写入同时完成三件事：凭据密文更新、expired 置 false、last_error 清空。
// app.go 拿到返回值后直接替换内存里的 cfg 缓存，内存与磁盘不会是两份状态。
func SaveConfigEx(s *Session, serviceToken string) (*StoredConfig, error) {
	userID, cuserID, passToken, ssecurity, cookies, region := s.snapshot()
	sec := Secret{
		CUserID:      cuserID,
		PassToken:    passToken,
		Ssecurity:    base64.StdEncoding.EncodeToString(ssecurity),
		Cookies:      cookies,
		ServiceToken: serviceToken,
	}
	plain, err := json.Marshal(sec)
	if err != nil {
		return nil, err
	}
	enc, err := encryptSecret(plain)
	if err != nil {
		return nil, err
	}
	cfg := StoredConfig{
		Version: configVersion,
		UserID:  userID,
		Region:  region,
		SavedAt: time.Now().Format(time.RFC3339),
		Payload: enc,
	}
	cfgMu.Lock()
	defer cfgMu.Unlock()
	// 昵称/头像不在凭据里，保存登录态时把已有的带过去，别被覆盖掉
	if old, oerr := ReadStoredConfig(); oerr == nil && old.UserID == userID {
		cfg.Nickname = old.Nickname
		cfg.AvatarURL = old.AvatarURL
		cfg.AvatarAt = old.AvatarAt
	}
	// 走到这里说明凭据是有效的，过期标记与上次错误一并清掉
	cfg.Expired = false
	cfg.LastError = ""
	buf, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := writeConfigAtomic(ConfigPath(), buf); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// ReadStoredConfig 只读配置文件本身（不解密凭据）。
func ReadStoredConfig() (*StoredConfig, error) {
	buf, err := os.ReadFile(ConfigPath())
	if err != nil {
		return nil, err
	}
	var cfg StoredConfig
	if err := json.Unmarshal(buf, &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// SaveProfile 把昵称与头像地址并入配置文件，其余字段（含密文凭据）原样保留。
func SaveProfile(userID, nickname, avatarURL string) error {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	cfg, err := ReadStoredConfig()
	if err != nil {
		// 还没登录过，没有配置文件可改；直接忽略，昵称仍然走内存
		return err
	}
	if userID != "" && cfg.UserID != "" && cfg.UserID != userID {
		return fmt.Errorf("配置文件属于账号 %s，与 %s 不一致", cfg.UserID, userID)
	}
	if nickname != "" {
		cfg.Nickname = nickname
	}
	if avatarURL != "" {
		cfg.AvatarURL = avatarURL
	}
	if HasCachedAvatar() {
		cfg.AvatarAt = time.Now().Format(time.RFC3339)
	}
	buf, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeConfigAtomic(ConfigPath(), buf)
}

// SetExpired 只改「账号已过期」这一个标记，凭据密文原样保留。
// 标记成过期后凭据仍然留着（用户可能只想暂时不重新扫码），
// 但界面会切到扫码视图，不会再拿失效票据发请求。
func SetExpired(v bool) error { return SetExpiredReason(v, "") }

// SetExpiredReason 与 SetExpired 相同，额外把判为过期的真实原因写进 last_error。
// 恢复（v=false）时 last_error 一并清空，配置文件不会留着过期的旧错因。
func SetExpiredReason(v bool, reason string) error {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	cfg, err := ReadStoredConfig()
	if err != nil {
		return err
	}
	if !v {
		reason = ""
	}
	if cfg.Expired == v && cfg.LastError == reason {
		return nil
	}
	cfg.Expired = v
	cfg.LastError = reason
	buf, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeConfigAtomic(ConfigPath(), buf)
}

// LoadConfig 读取配置并用其恢复会话。
func LoadConfig() (*Session, *StoredConfig, error) {
	path := ConfigPath()
	buf, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	var cfg StoredConfig
	if err := json.Unmarshal(buf, &cfg); err != nil {
		return nil, nil, fmt.Errorf("配置文件解析失败: %w", err)
	}
	plain, err := decryptSecret(cfg.Payload)
	if err != nil {
		return nil, &cfg, fmt.Errorf("凭据解密失败（可能换过电脑）: %w", err)
	}
	var sec Secret
	if err := json.Unmarshal(plain, &sec); err != nil {
		return nil, &cfg, err
	}
	ssecurity, err := base64.StdEncoding.DecodeString(sec.Ssecurity)
	if err != nil {
		return nil, &cfg, errors.New("ssecurity 数据损坏")
	}
	sess := NewSession(cfg.UserID, sec.CUserID, sec.PassToken, ssecurity, sec.Cookies, cfg.Region)
	return sess, &cfg, nil
}

// RemoveConfig 删除本地登录态。
func RemoveConfig() error {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	err := os.Remove(ConfigPath())
	if err != nil && os.IsNotExist(err) {
		return nil
	}
	return err
}
