package mifit

// RC4 实现（小米云 /app/v1 加密协议使用）。
// 协议约定：密钥为 base64 解码后的 signedNonce，实际使用前先丢弃 1024 字节密钥流。

type rc4State struct {
	s   [256]byte
	i   byte
	j   byte
}

func newRC4(key []byte) *rc4State {
	c := &rc4State{}
	if len(key) == 0 {
		key = []byte{0}
	}
	for i := 0; i < 256; i++ {
		c.s[i] = byte(i)
	}
	var j byte
	for i := 0; i < 256; i++ {
		j += c.s[i] + key[i%len(key)]
		c.s[i], c.s[j] = c.s[j], c.s[i]
	}
	return c
}

func (c *rc4State) xor(dst, src []byte) {
	for k := 0; k < len(src); k++ {
		c.i++
		c.j += c.s[c.i]
		c.s[c.i], c.s[c.j] = c.s[c.j], c.s[c.i]
		dst[k] = src[k] ^ c.s[c.s[c.i]+c.s[c.j]]
	}
}

// newKeystream 返回已丢弃前 1024 字节密钥流的 RC4 状态。
func newKeystream(key []byte) *rc4State {
	c := newRC4(key)
	drop := make([]byte, 1024)
	c.xor(drop, drop)
	return c
}

// rc4Crypt 用全新的（丢弃 1024 字节后的）密钥流加/解密。
func rc4Crypt(key, payload []byte) []byte {
	c := newKeystream(key)
	out := make([]byte, len(payload))
	c.xor(out, payload)
	return out
}
