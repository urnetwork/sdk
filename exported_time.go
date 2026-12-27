package sdk

import (
	"encoding/json"
	"time"
)

// conforms to `json.Marshaler` and `json.Unmarshaler`
type Time struct {
	impl time.Time
	// store this on the object to support gomobile "equals" and "hashCode"
	TimeStr string
}

func NewTimeUnixMilli(unixMilli int64) *Time {
	return newTime(time.UnixMilli(unixMilli))
}

func newTime(impl time.Time) *Time {
	return &Time{
		impl:    impl,
		TimeStr: impl.String(),
	}
}

func (self *Time) String() string {
	return self.TimeStr
}

func (self *Time) Cmp(b *Time) int {
	if self.impl.Before(b.impl) {
		return -1
	}
	if b.impl.Before(self.impl) {
		return 1
	}
	return 0
}

func (self *Time) toTime() time.Time {
	return self.impl
}

func (self *Time) UnixMilli() int64 {
	return self.impl.UnixMilli()
}

func (self *Time) MillisUntil() int64 {
	return int64(self.impl.Sub(time.Now()) / time.Millisecond)
}

func (self *Time) Format(layout string) string {
	return self.impl.Format(layout)
}

func (self *Time) UnmarshalJSON(b []byte) error {
	err := json.Unmarshal(b, &self.impl)
	if err != nil {
		return err
	}
	self.TimeStr = self.impl.String()
	return nil
}

func (self *Time) MarshalJSON() ([]byte, error) {
	return json.Marshal(self.impl)
}
