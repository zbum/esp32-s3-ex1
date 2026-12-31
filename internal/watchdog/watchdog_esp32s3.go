//go:build esp32s3

// Package watchdog drives the ESP32-S3 RTC watchdog.
//
// TinyGo disables every hardware watchdog at boot and its panic handler parks
// the CPU forever, so without this package any panic, CPU exception or
// deadlock leaves the board frozen until someone power-cycles it. The RTC
// watchdog runs from its own oscillator and resets the whole chip, radio
// included, even when the CPU is halted or interrupts are off.
package watchdog

import (
	"device/esp"
	"time"
)

const (
	writeKey = 0x50D83AA1

	// The counter runs from the internal RC_SLOW oscillator, nominally
	// 136 kHz. It is uncalibrated, so treat timeouts as approximate.
	slowClockHz = 136_000

	stageOff      = 0
	stageResetRTC = 4 // resets the CPU, all peripherals and the RTC domain

	resetPulse = 7 // longest reset pulse (3.2 us)
)

var started bool

// Start arms the watchdog. The chip resets unless Feed is called at least once
// per timeout.
func Start(timeout time.Duration) {
	ticks := uint32(uint64(timeout/time.Millisecond) * slowClockHz / 1000)
	// Hardware multiplies the stage 0 timeout by 2 << WDT_DELAY_SEL (eFuse).
	ticks >>= 1 + esp.EFUSE.GetRD_REPEAT_DATA1_WDT_DELAY_SEL()

	esp.RTC_CNTL.WDTWPROTECT.Set(writeKey)
	esp.RTC_CNTL.WDTCONFIG0.Set(0)
	esp.RTC_CNTL.WDTCONFIG1.Set(ticks)
	esp.RTC_CNTL.SetWDTCONFIG0_WDT_SYS_RESET_LENGTH(resetPulse)
	esp.RTC_CNTL.SetWDTCONFIG0_WDT_CPU_RESET_LENGTH(resetPulse)
	esp.RTC_CNTL.SetWDTCONFIG0_WDT_STG0(stageResetRTC)
	esp.RTC_CNTL.SetWDTCONFIG0_WDT_STG1(stageOff)
	esp.RTC_CNTL.SetWDTCONFIG0_WDT_STG2(stageOff)
	esp.RTC_CNTL.SetWDTCONFIG0_WDT_STG3(stageOff)
	esp.RTC_CNTL.WDTFEED.Set(1 << 31)
	esp.RTC_CNTL.SetWDTCONFIG0_WDT_EN(1)
	esp.RTC_CNTL.WDTWPROTECT.Set(0)
	started = true
}

// Feed restarts the timeout, and re-arms the watchdog if needed.
func Feed() {
	esp.RTC_CNTL.WDTWPROTECT.Set(writeKey)
	esp.RTC_CNTL.WDTFEED.Set(1 << 31)
	esp.RTC_CNTL.WDTWPROTECT.Set(0)
	Rearm()
}

// Rearm turns the watchdog back on, without feeding it, if something disabled
// it since Start: espradio does so while initializing the radio.
func Rearm() {
	if !started || Armed() {
		return
	}
	esp.RTC_CNTL.WDTWPROTECT.Set(writeKey)
	esp.RTC_CNTL.SetWDTCONFIG0_WDT_EN(1)
	esp.RTC_CNTL.WDTWPROTECT.Set(0)
}

// Armed reports whether the hardware watchdog is running.
func Armed() bool { return esp.RTC_CNTL.GetWDTCONFIG0_WDT_EN() != 0 }

// ResetCause returns the raw cause of the last reset. Notable values: 1 =
// power-on, 3 = espRestart, 16 = RTC watchdog, i.e. the firmware hung or panicked.
func ResetCause() uint32 {
	return esp.RTC_CNTL.GetRESET_STATE_RESET_CAUSE_PROCPU()
}
