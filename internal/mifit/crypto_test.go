package mifit

import (
	"encoding/base64"
	"testing"
)

// RFC 6229 §2, 256-bit key (bytes 1..32), keystream 偏移 1024 处的前 16 字节。
func TestRC4RFC6229(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	out := rc4Crypt(key, make([]byte, 16))
	if got := hexString(out); got != "7fec5bfd9f9b89ce6548309092d7e958" {
		t.Fatalf("RC4 与 RFC 6229 向量不一致: %s", got)
	}
}

func hexString(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, len(b)*2)
	for _, c := range b {
		out = append(out, digits[c>>4], digits[c&0x0f])
	}
	return string(out)
}

// 与参考实现（Python）逐字节比对签名与密文，防止协议细节走样。
func TestSignatureVectors(t *testing.T) {
	ssecurity, err := base64.StdEncoding.DecodeString("ZmFrZS1zc2VjdXJpdHktYnl0ZXMtZm9yLXRlc3Q=")
	if err != nil {
		t.Fatal(err)
	}
	nonce := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}
	sn := deriveSignedNonce(ssecurity, nonce)

	if got, want := b64Std(sn), "t+SGCu3kNDOEauOqO1GRexc0yCfxrZE3WeX3I8aS8hI="; got != want {
		t.Fatalf("signedNonce 不一致:\n got=%s\nwant=%s", got, want)
	}

	data := `{"start_time":1700000000,"end_time":1700086399,"key":"steps"}`
	path := "/app/v1/data/get_fitness_data_by_time"

	hashPlain := signRequest("POST", path, [][2]string{{"data", data}}, sn)
	if want := "8ag4MrVv8Ir/PR1xo3adKgiWJNY="; hashPlain != want {
		t.Fatalf("rc4_hash__ 不一致:\n got=%s\nwant=%s", hashPlain, want)
	}

	encData := b64Std(rc4Crypt(sn, []byte(data)))
	if want := "GBTktUtJ+uTm3MmTUnUJa1RZkhqWdZ3b242OIonDjhA5Vk0w6ehuRmhXkEH5vS6E4yLsEFyUmEShQ2Kksg=="; encData != want {
		t.Fatalf("data 密文不一致:\n got=%s\nwant=%s", encData, want)
	}

	encHash := b64Std(rc4Crypt(sn, []byte(hashPlain)))
	if want := "W1fw9WdJ2M2q/NbZIB0JJAtaw07tIsS8veGycQ=="; encHash != want {
		t.Fatalf("rc4_hash__ 密文不一致:\n got=%s\nwant=%s", encHash, want)
	}

	sig := signRequest("POST", path, [][2]string{{"data", encData}, {"rc4_hash__", encHash}}, sn)
	if want := "oH4QxfpQOy4Hwf0T5CkkyBg8Wqg="; sig != want {
		t.Fatalf("signature 不一致:\n got=%s\nwant=%s", sig, want)
	}
}

// 解密路径必须能还原出与加密前一致的 JSON。
func TestResponseRoundTrip(t *testing.T) {
	ssecurity := []byte("0123456789abcdef")
	nonce := []byte{9, 8, 7, 6, 5, 4, 3, 2, 1, 0, 0, 1}
	sn := deriveSignedNonce(ssecurity, nonce)
	plain := `{"code":0,"result":{"data_list":[]}}`
	body := b64Std(rc4Crypt(sn, []byte(plain)))

	got, err := decryptResponse([]byte(body), ssecurity, nonce)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != plain {
		t.Fatalf("解密结果不一致: %s", got)
	}
}
