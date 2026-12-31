package sdk

import (
	"bytes"
	"encoding/hex"
	"errors"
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

// An id's text in either form: 32 hex digits, or with dashes in 8-4-4-4-12.
func ParseId(src string) (*Id, error) {
	dst, err := connect.ParseId(src)
	if err != nil {
		return nil, err
	}
	return newId(dst), nil
}

// The id that a caller named in either form. False for no id and for the zero one.
func givenId(text string) (connect.Id, bool) {
	id, err := connect.ParseId(text)
	return id, err == nil && id != (connect.Id{})
}

// text in the one form that ids are compared, kept and keyed in, which is String's. One that is no id stays.
func idTextOf(text string) string {
	id, err := connect.ParseId(text)
	if err != nil {
		return text
	}
	return id.String()
}

// text in the 32 digits of a record, a card and a file's name. One that is no id stays.
func idDigitsOf(text string) string {
	id, err := connect.ParseId(text)
	if err != nil {
		return text
	}
	return hex.EncodeToString(id.Bytes())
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

// A string of either form (ParseId).
func (self *Id) UnmarshalJSON(src []byte) error {
	if len(src) != 34 && len(src) != 38 {
		return fmt.Errorf("invalid length for UUID: %v", len(src))
	}
	if src[0] != '"' || src[len(src)-1] != '"' {
		return errors.New("an id is a string")
	}
	id, err := connect.ParseId(string(src[1 : len(src)-1]))
	if err != nil {
		return err
	}
	self.id = id
	self.IdStr = encodeUuid(id)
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
