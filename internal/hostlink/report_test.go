package hostlink

import "testing"

func TestTheReportKeepsTheBandForSavingVMsOffTheFreeDisk(t *testing.T) {
	dir := t.TempDir()
	none, saving := measure(dir, 0, 0), measure(dir, 0, 1<<30)
	if saving.GetDiskFloorBytes() <= none.GetDiskFloorBytes() {
		t.Errorf("disk floor with 1 GiB to save = %d, without = %d; want it higher", saving.GetDiskFloorBytes(), none.GetDiskFloorBytes())
	}
}
