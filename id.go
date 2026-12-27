package sdk

import (
	"bytes"
	"encoding/hex"
	"fmt"

	"github.com/urnetwork/connect"
)

type Id struct {
	id [16]byte
	// store this on the object to support gomobile "equals" and "hashCode"
	IdStr string
}

func newId(id [16]byte) *Id {
	return &Id{
		id:    id,
		IdStr: encodeUuid(id),
	}
}

func NewId() *Id {
	return newId(connect.NewId())
}

func IdFromBytes(idBytes []byte) (*Id, error) {
	if len(idBytes) != 16 {
		return nil, fmt.Errorf("Id bytes must be length 16")
	}
	return newId([16]byte(idBytes)), nil
}

func RequireIdFromBytes(idBytes []byte) *Id {
	id, err := IdFromBytes(idBytes)
	if err != nil {
		panic(err)
	}
	return id
}

func ParseId(src string) (*Id, error) {
	dst, err := parseUuid(src)
	if err != nil {
		return nil, err
	}
	return newId(dst), nil
}

func (self *Id) Bytes() []byte {
	return self.id[:]
}

func (self *Id) String() string {
	return self.IdStr
}

/*
func (self *Id) StringForConsole() string {
	// the macOS console shows <private> for ids which makes them hard to debug
	// https://mjtsai.com/blog/2019/11/21/catalinas-log-cant-be-unprivatised/
	// note this can be decoded with `echo -n "obase=16;<id>" | bc | xxd -r -p`
	i := &big.Int{}
	i.SetBytes([]byte(self.String()))
	return i.Text(10)
}
*/

func (self *Id) Cmp(b *Id) int {
	for i, v := range self.id {
		if v < b.id[i] {
			return -1
		}
		if b.id[i] < v {
			return 1
		}
	}
	return 0
}

func (self *Id) toConnectId() connect.Id {
	return self.id
}

func (self *Id) MarshalJSON() ([]byte, error) {
	var buf [16]byte
	copy(buf[0:16], self.id[0:16])
	var buff bytes.Buffer
	buff.WriteByte('"')
	buff.WriteString(encodeUuid(buf))
	buff.WriteByte('"')
	b := buff.Bytes()
	// gmLog("MARSHAL ID TO: %s", string(b))
	return b, nil
}

func (self *Id) UnmarshalJSON(src []byte) error {
	if len(src) != 38 {
		return fmt.Errorf("invalid length for UUID: %v", len(src))
	}
	buf, err := parseUuid(string(src[1 : len(src)-1]))
	if err != nil {
		return err
	}
	self.id = buf
	self.IdStr = encodeUuid(buf)
	return nil
}

// Android support

// func (self *Id) IdEquals(b *Id) bool {
// 	if b == nil {
// 		return false
// 	}
// 	return self.id == b.id
// }

// func (self *Id) IdHashCode() int32 {
// 	h := fnv.New32()
// 	h.Write(self.id[:])
// 	return int32(h.Sum32())
// }

// parseUuid converts a string UUID in standard form to a byte array.
func parseUuid(src string) (dst [16]byte, err error) {
	switch len(src) {
	case 36:
		src = src[0:8] + src[9:13] + src[14:18] + src[19:23] + src[24:]
	case 32:
		// dashes already stripped, assume valid
	default:
		// assume invalid.
		return dst, fmt.Errorf("cannot parse UUID %v", src)
	}

	buf, err := hex.DecodeString(src)
	if err != nil {
		return dst, err
	}

	copy(dst[:], buf)
	return dst, err
}

// The canonical text form, lowercase hex in 8-4-4-4-12 groups, as
// fmt's %x-%x-%x-%x-%x of the five byte ranges writes it. Encoded in place,
// it allocates only the string: the contract stats tracker encodes ids for
// every contract on every stats epoch, where fmt allocated each boxed slice,
// its buffer and the string.
func encodeUuid(src [16]byte) string {
	var dst [36]byte
	encodeUuidTo(&dst, src)
	return string(dst[:])
}

// The canonical text form (encodeUuid) written into dst, allocating nothing:
// for a caller that hashes the text rather than keeping it
// (logRedactor.idToken).
func encodeUuidTo(dst *[36]byte, src [16]byte) {
	hex.Encode(dst[0:8], src[0:4])
	dst[8] = '-'
	hex.Encode(dst[9:13], src[4:6])
	dst[13] = '-'
	hex.Encode(dst[14:18], src[6:8])
	dst[18] = '-'
	hex.Encode(dst[19:23], src[8:10])
	dst[23] = '-'
	hex.Encode(dst[24:36], src[10:16])
}
