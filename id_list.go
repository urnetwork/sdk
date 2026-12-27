package sdk

type IdList struct {
	exportedList[*Id]
}

func NewIdList() *IdList {
	return &IdList{
		exportedList: *newExportedList[*Id](),
	}
}

func (self *IdList) Contains(v *Id) bool {
	for _, value := range self.values {
		if value == v {
			return true
		}
		if value == nil || v == nil {
			continue
		}
		if value.Cmp(v) == 0 {
			return true
		}
	}
	return false
}
