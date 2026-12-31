# Personal settings (WiFi password etc.), see local.mk.example.
-include local.mk

# TinyGo rejects Go versions newer than it supports.
GOTOOLCHAIN ?= go1.26.0
export GOTOOLCHAIN

TARGET     ?= esp32s3-generic
CHIP       ?= esp32s3
# The connected board; set PORT yourself when several are plugged in.
PORT       ?= $(wildcard /dev/cu.usbmodem*)
OUT        ?= build/firmware.bin
BAUD       ?= 460800
MON_BAUD   ?= 115200
RESET      ?= default

ESPFLASHER ?= $(shell go env GOPATH)/bin/espflasher

SSID          ?=
PASSWORD      ?=
PUSH_URL      ?=
PUSH_JOB      ?= esp32-s3-ex1
PUSH_INSTANCE ?= esp32-s3

LDFLAGS =
ifneq ($(strip $(SSID)),)
ifeq ($(strip $(PASSWORD)),)
$(warning PASSWORD is empty: the board can only join an open WiFi network)
endif
# Values pass through two parsers, tinygo's -ldflags splitter and the shell, so
# quote them for both. Passwords may then contain spaces, $, quotes and so on.
ldquote = '$(subst ','"'"',$(1))'
shquote = '$(subst ','\'',$(1))'
LDFLAGS = -ldflags=$(call shquote,\
 -X $(call ldquote,main.ssid=$(SSID)) \
 -X $(call ldquote,main.password=$(PASSWORD)) \
 -X $(call ldquote,main.pushURL=$(PUSH_URL)) \
 -X $(call ldquote,main.pushJob=$(PUSH_JOB)) \
 -X $(call ldquote,main.pushInstance=$(PUSH_INSTANCE)))
endif

# The port, or an error unless exactly one is known.
CHECKED_PORT = $(if $(filter 1,$(words $(PORT))),$(PORT),$(error \
  $(if $(PORT),several boards found: $(PORT). Choose one with PORT=<port>,no board found: check the USB cable or set PORT)))

.PHONY: build flash monitor all clean test help

help:
	@echo "Targets:"
	@echo "  build     - compile firmware (WS2812 + ST7789V3 console) to $(OUT)"
	@echo "  flash     - flash firmware to board on $(PORT)"
	@echo "  monitor   - open serial monitor on $(PORT)"
	@echo "  all       - build, flash, then monitor"
	@echo "  clean     - remove build artifacts"
	@echo "  test      - run host-side go tests"
	@echo ""
	@echo "Variables (put them in local.mk, or override with VAR=value):"
	@echo "  TARGET=$(TARGET)   CHIP=$(CHIP)"
	@echo "  PORT=$(PORT)"
	@echo "  BAUD=$(BAUD)   MON_BAUD=$(MON_BAUD)   RESET=$(RESET)"
	@echo "  SSID, PASSWORD   - WiFi credentials (omit to disable WiFi/push)"
	@echo "  PUSH_URL         - Prometheus Pushgateway base (e.g. http://host:9091)"
	@echo "  PUSH_JOB=$(PUSH_JOB)   PUSH_INSTANCE=$(PUSH_INSTANCE)"

build:
	@mkdir -p $(dir $(OUT))
	@echo "tinygo build -target $(TARGET) -o $(OUT)  (SSID=$(SSID) PUSH_URL=$(PUSH_URL) PUSH_INSTANCE=$(PUSH_INSTANCE))"
	@tinygo build -target $(TARGET) $(LDFLAGS) -o $(OUT) .

flash: build
	$(ESPFLASHER) -port $(CHECKED_PORT) -chip $(CHIP) -baud $(BAUD) -reset $(RESET) $(OUT)

monitor:
	tinygo monitor -port $(CHECKED_PORT) -baudrate $(MON_BAUD)

all: flash monitor

clean:
	rm -rf build

test:
	go test ./...
