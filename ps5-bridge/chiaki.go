package main

/*
#include <stdlib.h>
#include <stdint.h>
#include "chiaki_shim.h"
*/
import "C"
import (
	"errors"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"unsafe"
)

type ProbeResult struct {
	State    string `json:"state"` // "ready", "standby", "offline"
	HostAddr string `json:"host"`
	HostName string `json:"name"`
	HostID   string `json:"hostId"`
	HostType string `json:"target"`
	IsPS5    bool   `json:"ps5"`
}

func chiakiProbe(targetHost, matchHostID string, timeoutMs int) (ProbeResult, bool) {
	var cTarget, cMatch *C.char
	if targetHost != "" {
		cTarget = C.CString(targetHost)
		defer C.free(unsafe.Pointer(cTarget))
	}
	if matchHostID != "" {
		cMatch = C.CString(matchHostID)
		defer C.free(unsafe.Pointer(cMatch))
	}
	var out C.beam_ps5_probe_result_t
	rc := C.beam_chiaki_probe(cTarget, cMatch, C.int(timeoutMs), &out)
	if rc <= 0 {
		return ProbeResult{State: "offline"}, false
	}
	st := "offline"
	switch out.state {
	case 1:
		st = "ready"
	case 2:
		st = "standby"
	}
	return ProbeResult{
		State:    st,
		HostAddr: C.GoString(&out.host_addr[0]),
		HostName: C.GoString(&out.host_name[0]),
		HostID:   C.GoString(&out.host_id[0]),
		HostType: C.GoString(&out.host_type[0]),
		IsPS5:    out.is_ps5 != 0,
	}, true
}

func chiakiWakeup(host, registKeyHex string, isPS5 bool) error {
	cHost := C.CString(host)
	defer C.free(unsafe.Pointer(cHost))
	cKey := C.CString(registKeyHex)
	defer C.free(unsafe.Pointer(cKey))
	p := C.int(0)
	if isPS5 {
		p = 1
	}
	rc := C.beam_chiaki_wakeup(cHost, cKey, p)
	if rc != 0 {
		return errors.New("chiaki_discovery_wakeup failed")
	}
	return nil
}

func chiakiPair(host string, accountID []byte, pin uint32, isPS5 bool) (registKey []byte, morning []byte, nickname, mac string, err error) {
	C.beam_chiaki_global_init()
	if len(accountID) != 8 {
		return nil, nil, "", "", fmt.Errorf("PSN Account ID must decode to exactly 8 bytes (got %d)", len(accountID))
	}
	cHost := C.CString(host)
	defer C.free(unsafe.Pointer(cHost))
	p := C.int(0)
	if isPS5 {
		p = 1
	}
	var res C.beam_ps5_regist_result_t
	var errBuf [256]C.char
	rc := C.beam_chiaki_regist(cHost, (*C.uint8_t)(unsafe.Pointer(&accountID[0])), C.uint32_t(pin), p, &res, &errBuf[0], C.size_t(len(errBuf)))
	if rc != 0 {
		return nil, nil, "", "", errors.New(C.GoString(&errBuf[0]))
	}
	rk := C.GoBytes(unsafe.Pointer(&res.regist_key[0]), 16)
	m := C.GoBytes(unsafe.Pointer(&res.morning[0]), 16)
	return rk, m, C.GoString(&res.nickname[0]), C.GoString(&res.mac[0]), nil
}

type ChiakiHandlers struct {
	OnVideo func([]byte)
	OnAudio func([]byte)
	OnEvent func(eventType int, quitReason int, reasonStr string)
}

var (
	handleSeq uint64
	handleMu  sync.RWMutex
	handles   = map[uintptr]*ChiakiHandlers{}
)

//export goChiakiVideoSample
func goChiakiVideoSample(handleID C.uintptr_t, buf unsafe.Pointer, size C.int) {
	handleMu.RLock()
	h := handles[uintptr(handleID)]
	handleMu.RUnlock()
	if h == nil || h.OnVideo == nil || size <= 0 {
		return
	}
	data := C.GoBytes(buf, size)
	h.OnVideo(data)
}

//export goChiakiAudioFrame
func goChiakiAudioFrame(handleID C.uintptr_t, buf unsafe.Pointer, size C.int) {
	handleMu.RLock()
	h := handles[uintptr(handleID)]
	handleMu.RUnlock()
	if h == nil || h.OnAudio == nil || size <= 0 {
		return
	}
	data := C.GoBytes(buf, size)
	h.OnAudio(data)
}

//export goChiakiEvent
func goChiakiEvent(handleID C.uintptr_t, eventType C.int, quitReason C.int, reasonStr *C.char) {
	handleMu.RLock()
	h := handles[uintptr(handleID)]
	handleMu.RUnlock()
	if h == nil || h.OnEvent == nil {
		return
	}
	rs := ""
	if reasonStr != nil {
		rs = C.GoString(reasonStr)
	}
	h.OnEvent(int(eventType), int(quitReason), rs)
}

//export goChiakiLog
func goChiakiLog(level C.int, msg *C.char) {
	if msg == nil {
		return
	}
	log.Printf("[chiaki/%d] %s", int(level), C.GoString(msg))
}

type ChiakiSession struct {
	id        uintptr
	ptr       *C.beam_ps5_session_t
	mu        sync.Mutex
	done      bool
	connected atomic.Bool
}

func startChiakiSession(cfg *PS5Config, width, height, fps, bitrate int, handlers *ChiakiHandlers) (*ChiakiSession, error) {
	regKey, err := cfg.registKeyBytes()
	if err != nil || len(regKey) == 0 {
		return nil, errors.New("invalid registKey in ps5.json")
	}
	rpKey, err := cfg.rpKeyBytes()
	if err != nil || len(rpKey) == 0 {
		return nil, errors.New("invalid rpKey in ps5.json")
	}

	id := uintptr(atomic.AddUint64(&handleSeq, 1))
	handleMu.Lock()
	handles[id] = handlers
	handleMu.Unlock()

	cHost := C.CString(cfg.Host)
	defer C.free(unsafe.Pointer(cHost))
	errBuf := make([]C.char, 256)
	isPS5 := C.int(0)
	if cfg.PS5 {
		isPS5 = 1
	}

	ptr := C.beam_chiaki_session_start(
		C.uintptr_t(id),
		cHost,
		(*C.uint8_t)(unsafe.Pointer(&regKey[0])), C.size_t(len(regKey)),
		(*C.uint8_t)(unsafe.Pointer(&rpKey[0])), C.size_t(len(rpKey)),
		C.uint(width), C.uint(height), C.uint(fps), C.uint(bitrate),
		isPS5,
		&errBuf[0], C.size_t(len(errBuf)),
	)
	if ptr == nil {
		handleMu.Lock()
		delete(handles, id)
		handleMu.Unlock()
		return nil, errors.New(C.GoString(&errBuf[0]))
	}
	return &ChiakiSession{id: id, ptr: ptr}, nil
}

func (s *ChiakiSession) SetController(buttons uint32, l2, r2 uint8, lx, ly, rx, ry int16, touchActive uint8, tx, ty uint16) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done || s.ptr == nil {
		return
	}
	C.beam_chiaki_session_set_controller(
		s.ptr,
		C.uint32_t(buttons),
		C.uint8_t(l2), C.uint8_t(r2),
		C.int16_t(lx), C.int16_t(ly), C.int16_t(rx), C.int16_t(ry),
		C.uint8_t(touchActive), C.uint16_t(tx), C.uint16_t(ty),
	)
}

func (s *ChiakiSession) MarkConnected() {
	s.connected.Store(true)
}

func (s *ChiakiSession) RequestIDR() {
	if !s.connected.Load() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done || s.ptr == nil {
		return
	}
	C.beam_chiaki_session_request_idr(s.ptr)
}

func (s *ChiakiSession) GotoBed() error {
	if !s.connected.Load() {
		return errors.New("PS5 session not connected")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done || s.ptr == nil {
		return errors.New("PS5 session closed")
	}
	if rc := C.beam_chiaki_session_goto_bed(s.ptr); rc != 0 {
		return errors.New("chiaki_session_goto_bed failed")
	}
	return nil
}

func (s *ChiakiSession) Stop() {
	s.mu.Lock()
	if s.done || s.ptr == nil {
		s.mu.Unlock()
		return
	}
	s.done = true
	ptr := s.ptr
	s.ptr = nil
	s.mu.Unlock()

	handleMu.Lock()
	delete(handles, s.id)
	handleMu.Unlock()

	C.beam_chiaki_session_stop_and_free(ptr)
}
