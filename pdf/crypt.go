package pdf

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rc4"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"fmt"
	"hash"
)

// security decrypts a document encrypted by the Standard security handler.
type security struct {
	key        []byte
	stm, str   cryptMethod
	encRef     Ref // the Encrypt dictionary, which is never encrypted
	encMeta    bool
	identities map[Name]bool // crypt filter names that mean "not encrypted"
}

type cryptMethod int

const (
	cryptIdentity cryptMethod = iota
	cryptRC4
	cryptAESV2
	cryptAESV3
)

var padding = []byte{
	0x28, 0xbf, 0x4e, 0x5e, 0x4e, 0x75, 0x8a, 0x41, 0x64, 0x00, 0x4e, 0x56, 0xff, 0xfa, 0x01, 0x08,
	0x2e, 0x2e, 0x00, 0xb6, 0xd0, 0x68, 0x3e, 0x80, 0x2f, 0x0c, 0xa9, 0xfe, 0x64, 0x53, 0x69, 0x7a,
}

func (d *Document) initSecurity(password string) error {
	enc := d.Dict(d.trailer["Encrypt"])
	if enc == nil {
		return fmt.Errorf("pdf: unreadable Encrypt dictionary")
	}
	if f := d.Name(enc["Filter"]); f != "Standard" {
		return fmt.Errorf("pdf: unsupported security handler %q", f)
	}
	s := &security{encMeta: true, identities: map[Name]bool{"Identity": true}}
	if r, ok := d.trailer["Encrypt"].(Ref); ok {
		s.encRef = r
	}
	if b, ok := d.Resolve(enc["EncryptMetadata"]).(bool); ok {
		s.encMeta = b
	}
	v, _ := d.Int(enc["V"])
	r, _ := d.Int(enc["R"])
	str := func(k Name) []byte { st, _ := d.Resolve(enc[k]).(String); return []byte(st) }
	o, u := str("O"), str("U")
	var id []byte
	if ids := d.Array(d.trailer["ID"]); len(ids) > 0 {
		st, _ := d.Resolve(ids[0]).(String)
		id = []byte(st)
	}
	p, _ := d.Int(enc["P"])

	length := 40
	if l, ok := d.Int(enc["Length"]); ok && l >= 40 && l <= 256 {
		length = l
	}
	s.stm, s.str = cryptRC4, cryptRC4
	if v >= 4 {
		cf := d.Dict(enc["CF"])
		method := func(name Name) cryptMethod {
			if name == "" || name == "Identity" {
				return cryptIdentity
			}
			f := d.Dict(cf[name])
			switch d.Name(f["CFM"]) {
			case "V2":
				if l, ok := d.Int(f["Length"]); ok && l > 0 {
					length = l * 8
					if l > 32 { // some writers give bits, not bytes
						length = l
					}
				}
				return cryptRC4
			case "AESV2":
				length = 128
				return cryptAESV2
			case "AESV3":
				length = 256
				return cryptAESV3
			}
			s.identities[name] = true
			return cryptIdentity
		}
		s.stm = method(d.Name(enc["StmF"]))
		s.str = method(d.Name(enc["StrF"]))
	}

	if r >= 5 {
		ue, oe := str("UE"), str("OE")
		if len(u) < 48 || len(o) < 48 {
			return fmt.Errorf("pdf: malformed AES-256 encryption dictionary")
		}
		pw := []byte(password)
		if len(pw) > 127 {
			pw = pw[:127]
		}
		h := func(salt, udata []byte) []byte { return hashV5(r, pw, salt, udata) }
		var keyKey, wrapped []byte
		switch {
		case bytes.Equal(h(u[32:40], nil), u[:32]):
			keyKey, wrapped = h(u[40:48], nil), ue
		case bytes.Equal(h(o[32:40], u[:48]), o[:32]):
			keyKey, wrapped = h(o[40:48], u[:48]), oe
		default:
			return ErrPassword
		}
		if len(wrapped) < 32 {
			return fmt.Errorf("pdf: malformed AES-256 encryption dictionary")
		}
		block, _ := aes.NewCipher(keyKey)
		s.key = make([]byte, 32)
		cipher.NewCBCDecrypter(block, make([]byte, 16)).CryptBlocks(s.key, wrapped[:32])
		d.crypt = s
		return nil
	}

	n := length / 8
	if r == 2 {
		n = 5
	}
	fileKey := func(pw []byte) []byte {
		m := md5.New()
		m.Write(pad(pw))
		m.Write(o)
		var pb [4]byte
		binary.LittleEndian.PutUint32(pb[:], uint32(int32(p)))
		m.Write(pb[:])
		m.Write(id)
		if r >= 4 && !s.encMeta {
			m.Write([]byte{0xff, 0xff, 0xff, 0xff})
		}
		k := m.Sum(nil)
		if r >= 3 {
			for range 50 {
				sum := md5.Sum(k[:n])
				k = sum[:]
			}
		}
		return k[:min(n, len(k))]
	}
	userOK := func(key []byte) bool {
		if r == 2 {
			return bytes.Equal(rc4Crypt(key, padding), u)
		}
		m := md5.New()
		m.Write(padding)
		m.Write(id)
		x := rc4Crypt(key, m.Sum(nil))
		for i := 1; i <= 19; i++ {
			x = rc4Crypt(xorKey(key, byte(i)), x)
		}
		return len(u) >= 16 && bytes.Equal(x, u[:16])
	}
	ownerToUser := func(pw []byte) []byte {
		k := md5.Sum(pad(pw))
		ok := k[:]
		if r >= 3 {
			for range 50 {
				sum := md5.Sum(ok)
				ok = sum[:]
			}
		}
		ok = ok[:min(n, len(ok))]
		if r == 2 {
			return rc4Crypt(ok, o)
		}
		x := o
		for i := 19; i >= 0; i-- {
			x = rc4Crypt(xorKey(ok, byte(i)), x)
		}
		return x
	}
	for _, pw := range [][]byte{[]byte(password), ownerToUser([]byte(password)), nil} {
		if key := fileKey(pw); userOK(key) {
			s.key = key
			d.crypt = s
			return nil
		}
	}
	return ErrPassword
}

func pad(pw []byte) []byte {
	out := make([]byte, 32)
	n := copy(out, pw)
	copy(out[n:], padding)
	return out
}

func xorKey(key []byte, x byte) []byte {
	out := make([]byte, len(key))
	for i, b := range key {
		out[i] = b ^ x
	}
	return out
}

func rc4Crypt(key, data []byte) []byte {
	c, err := rc4.NewCipher(key)
	if err != nil {
		return data
	}
	out := make([]byte, len(data))
	c.XORKeyStream(out, data)
	return out
}

// hashV5 is the password hash of AES-256 encryption: SHA-256 for revision
// 5, and the iterated algorithm 2.B of ISO 32000-2 for revision 6.
func hashV5(r int, pw, salt, udata []byte) []byte {
	sum := sha256.Sum256(bytes.Join([][]byte{pw, salt, udata}, nil))
	k := sum[:]
	if r < 6 {
		return k
	}
	for i := 0; ; {
		k1 := bytes.Repeat(bytes.Join([][]byte{pw, k, udata}, nil), 64)
		block, _ := aes.NewCipher(k[:16])
		e := make([]byte, len(k1))
		cipher.NewCBCEncrypter(block, k[16:32]).CryptBlocks(e, k1)
		mod := 0
		for _, b := range e[:16] {
			mod += int(b) // 256 ≡ 1 (mod 3), so the sum has the number's remainder
		}
		var h hash.Hash
		switch mod % 3 {
		case 0:
			h = sha256.New()
		case 1:
			h = sha512.New384()
		default:
			h = sha512.New()
		}
		h.Write(e)
		k = h.Sum(nil)
		i++
		if i >= 64 && int(e[len(e)-1]) <= i-32 {
			break
		}
	}
	return k[:32]
}

func (s *security) objectKey(ref Ref, aesSalt bool) []byte {
	m := md5.New()
	m.Write(s.key)
	m.Write([]byte{byte(ref.Num), byte(ref.Num >> 8), byte(ref.Num >> 16), byte(ref.Gen), byte(ref.Gen >> 8)})
	if aesSalt {
		m.Write([]byte("sAlT"))
	}
	return m.Sum(nil)[:min(len(s.key)+5, 16)]
}

func (s *security) decrypt(data []byte, ref Ref, method cryptMethod) []byte {
	switch method {
	case cryptRC4:
		return rc4Crypt(s.objectKey(ref, false), data)
	case cryptAESV2:
		return aesDecrypt(s.objectKey(ref, true), data)
	case cryptAESV3:
		return aesDecrypt(s.key, data)
	}
	return data
}

// aesDecrypt decrypts AES-CBC data that begins with its IV, removing the
// padding when it is well formed.
func aesDecrypt(key, data []byte) []byte {
	if len(data) < 32 {
		return nil
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return data
	}
	ct := data[16:]
	ct = ct[:len(ct)/16*16]
	out := make([]byte, len(ct))
	cipher.NewCBCDecrypter(block, data[:16]).CryptBlocks(out, ct)
	if n := int(out[len(out)-1]); n >= 1 && n <= 16 && n <= len(out) {
		ok := true
		for _, b := range out[len(out)-n:] {
			ok = ok && int(b) == n
		}
		if ok {
			out = out[:len(out)-n]
		}
	}
	return out
}

// decryptObject decrypts the strings in an object read from the file.
func (s *security) decryptObject(o Object, ref Ref) Object {
	if ref == s.encRef {
		return o
	}
	var walk func(Object, int) Object
	walk = func(o Object, depth int) Object {
		if depth > maxDepth {
			return o
		}
		switch v := o.(type) {
		case String:
			return String(s.decrypt([]byte(v), ref, s.str))
		case Array:
			for i, e := range v {
				v[i] = walk(e, depth+1)
			}
		case Dict:
			for k, e := range v {
				v[k] = walk(e, depth+1)
			}
		case *Stream:
			walk(v.Dict, depth+1)
		}
		return o
	}
	return walk(o, 0)
}

func (s *security) decryptStream(st *Stream) []byte {
	switch st.Dict["Type"] {
	case Name("XRef"):
		return st.raw
	case Name("Metadata"):
		if !s.encMeta {
			return st.raw
		}
	}
	names, params := filterList(st.doc, st.Dict)
	for i, n := range names {
		if n != "Crypt" {
			continue
		}
		name := Name("Identity")
		if i < len(params) {
			if p := st.doc.Dict(params[i]); p != nil {
				if nm, ok := p["Name"].(Name); ok {
					name = nm
				}
			}
		}
		if s.identities[name] {
			return st.raw
		}
	}
	return s.decrypt(st.raw, st.ref, s.stm)
}
