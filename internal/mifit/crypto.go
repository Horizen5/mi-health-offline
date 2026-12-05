package mifit

import (
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"
	"time"
)

// genNonce 生成 8 字节随机数 + 当前分钟数(大端 uint32)，共 12 字节。
func genNonce() ([]byte, error) {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf[:8]); err != nil {
		return nil, err
	}
	binary.BigEndian.PutUint32(buf[8:], uint32(time.Now().Unix()/60))
	return buf, nil
}

// deriveSignedNonce = SHA256(ssecurity || nonce)
func deriveSignedNonce(ssecurity, nonce []byte) []byte {
	h := sha256.New()
	h.Write(ssecurity)
	h.Write(nonce)
	return h.Sum(nil)
}

func b64Std(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// signRequest 计算请求签名：
//
//	base64( SHA1( METHOD & path & k1=v1 & k2=v2 & base64(signedNonce) ) )
func signRequest(method, path string, pairs [][2]string, signedNonce []byte) string {
	parts := make([]string, 0, len(pairs)+3)
	parts = append(parts, strings.ToUpper(method), path)
	for _, kv := range pairs {
		parts = append(parts, kv[0]+"="+kv[1])
	}
	parts = append(parts, b64Std(signedNonce))
	sum := sha1.Sum([]byte(strings.Join(parts, "&")))
	return b64Std(sum[:])
}

func trimWS(s string) string {
	return strings.NewReplacer("\r", "", "\n", "", "\t", "", " ", "").Replace(s)
}

func decodeB64(s string) ([]byte, error) {
	s = trimWS(s)
	if s == "" {
		return nil, errors.New("空响应")
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "=")); err == nil {
		return b, nil
	}
	return nil, errors.New("响应不是合法的 base64")
}
