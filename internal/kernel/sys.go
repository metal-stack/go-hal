package kernel

import (
	"fmt"
	"os"
)

type FirmwareMode int

const (
	BIOS FirmwareMode = iota + 1
	EFI
)

var (
	sysFirmware = "/sys/firmware/efi"
)

// Firmware returns either EFI or BIOS, depending on the boot method.
func Firmware() FirmwareMode {
	_, err := os.Stat(sysFirmware)
	if os.IsNotExist(err) {
		return BIOS
	}
	return EFI
}

func SecureBootEnabled() (bool, error) {
	const p = "/sys/firmware/efi/efivars/SecureBoot-8be4df61-93ca-11d2-aa0d-00e098032b8c"
	b, err := os.ReadFile(p)
	if err != nil {
		return false, err
	}
	if len(b) < 5 {
		return false, fmt.Errorf("unexpected SecureBoot var length %d", len(b))
	}
	return b[4] == 1, nil
}
