//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_cloud_part_rules.go -- what a machine consists of in the person's own
// cloud, and what a delete left there. A person sees each thing that costs them
// money, with the cloud's own page of it, and can end it from here.

// What a part is (SidecarCloudPart.KindId).
const (
	SidecarCloudPartVm = "vm"
	// the disk with the data
	SidecarCloudPartDisk = "disk"
	// the machine's own small disk, and its address: they come and go with it
	SidecarCloudPartBootDisk = "boot_disk"
	SidecarCloudPartAddress  = "address"
	SidecarCloudPartNetwork  = "network"
	// what lets the person's devices in
	SidecarCloudPartAccess = "access"
	// AWS's own entry of the whole, a CloudFormation stack
	SidecarCloudPartStack = "stack"
)

// How a part stands (SidecarCloudPart.StateId).
const (
	SidecarCloudPartThere = "there"
	SidecarCloudPartGone  = "gone"
	// nobody here can tell: it may be there
	SidecarCloudPartMaybe = "maybe"
)

// The machine and its disk are deleted and cost nothing any more, and the free
// rest waits for the delete to be run again (SidecarCloudMachine.StateId):
// FinishDelete.
const SidecarCloudMachineEmptied = "emptied"

const (
	// the machine and its disk are deleted, and the cloud kept something free.
	// ErrorText or NoticeText names it (ErrorId)
	SidecarCloudErrorLeft = "CLOUD_LEFT"
	// the link handed in isn't the one from the outputs of this stack
	// (NoticeErrorId)
	SidecarCloudErrorConsoleLink = "console_link"
)

// One thing in the person's own cloud. Immutable.
type SidecarCloudPart struct {
	KindId string `json:"kind_id"`
	// its name there, "" for none
	Name    string `json:"name"`
	StateId string `json:"state_id"`
	// the cloud bills for it while it is there
	Costs bool `json:"costs"`
	// the cloud's own page of it, "" for none
	ConsoleUrl string `json:"console_url"`
}

type SidecarCloudPartList struct {
	exportedList[*SidecarCloudPart]
}

func NewSidecarCloudPartList() *SidecarCloudPartList {
	return &SidecarCloudPartList{
		exportedList: *newExportedList[*SidecarCloudPart](),
	}
}

// What a delete left (SidecarCloudMachinesSnapshot.Left).
type sidecarCloudErased struct {
	parts []*SidecarCloudPart
	// the network still names the deleted machine as its mail computer
	indexerStands bool
}

// The cloud that what a delete told is about (LeftCloudId): cloudId, the deleted
// machine's, where something is left, the network still names it, or the delete was
// refused with CLOUD_LEFT, else "".
func sidecarCloudLeftIn(cloudId string, erased *sidecarCloudErased, noticeErrorId string) string {
	if erased != nil && (len(erased.parts) != 0 || erased.indexerStands) || noticeErrorId == SidecarCloudErrorLeft {
		return cloudId
	}
	return ""
}
