package dnsguard

import (
	"errors"
	"fmt"
	"net/netip"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The WFP types and constants below follow fwptypes.h / fwpmtypes.h /
// fwpmu.h, with the 64-bit layout (amd64, arm64) checked by the tests.

var (
	fwpuclnt                      = windows.NewLazySystemDLL("fwpuclnt.dll")
	procFwpmEngineOpen0           = fwpuclnt.NewProc("FwpmEngineOpen0")
	procFwpmEngineClose0          = fwpuclnt.NewProc("FwpmEngineClose0")
	procFwpmTransactionBegin0     = fwpuclnt.NewProc("FwpmTransactionBegin0")
	procFwpmTransactionCommit0    = fwpuclnt.NewProc("FwpmTransactionCommit0")
	procFwpmTransactionAbort0     = fwpuclnt.NewProc("FwpmTransactionAbort0")
	procFwpmSubLayerAdd0          = fwpuclnt.NewProc("FwpmSubLayerAdd0")
	procFwpmFilterAdd0            = fwpuclnt.NewProc("FwpmFilterAdd0")
	procFwpmGetAppIdFromFileName0 = fwpuclnt.NewProc("FwpmGetAppIdFromFileName0")
	procFwpmFreeMemory0           = fwpuclnt.NewProc("FwpmFreeMemory0")
)

type fwpByteBlob struct {
	size uint32
	data *uint8
}

type fwpmDisplayData0 struct {
	name        *uint16
	description *uint16
}

type fwpValue0 struct {
	typ   uint32
	value uintptr
}

type fwpmFilterCondition0 struct {
	fieldKey       windows.GUID
	matchType      uint32
	conditionValue fwpValue0
}

type fwpmAction0 struct {
	typ        uint32
	filterType windows.GUID
}

type fwpmFilter0 struct {
	filterKey           windows.GUID
	displayData         fwpmDisplayData0
	flags               uint32
	providerKey         *windows.GUID
	providerData        fwpByteBlob
	layerKey            windows.GUID
	subLayerKey         windows.GUID
	weight              fwpValue0
	numFilterConditions uint32
	filterCondition     *fwpmFilterCondition0
	action              fwpmAction0
	_                   [4]byte // the union after action is 8-byte aligned
	providerContextKey  windows.GUID
	reserved            *windows.GUID
	filterID            uint64
	effectiveWeight     fwpValue0
}

type fwpmSession0 struct {
	sessionKey           windows.GUID
	displayData          fwpmDisplayData0
	flags                uint32
	txnWaitTimeoutInMSec uint32
	processID            uint32
	sid                  *windows.SID
	username             *uint16
	kernelMode           int32
}

type fwpmSublayer0 struct {
	subLayerKey  windows.GUID
	displayData  fwpmDisplayData0
	flags        uint32
	providerKey  *windows.GUID
	providerData fwpByteBlob
	weight       uint16
}

const (
	rpcCAuthnWinNT     = 10
	sessionFlagDynamic = 0x1

	fwpUint8        = 1
	fwpUint16       = 2
	fwpUint32       = 3
	fwpByteBlobType = 12
	fwpByteArray16  = 11

	matchEqual       = 0
	matchFlagsAllSet = 6

	actionBlock  = 0x1 | 0x1000
	actionPermit = 0x2 | 0x1000

	conditionFlagIsLoopback = 0x1
)

var (
	layerConnectV4 = windows.GUID{Data1: 0xc38d57d1, Data2: 0x05a7, Data3: 0x4c33, Data4: [8]byte{0x90, 0x4f, 0x7f, 0xbc, 0xee, 0xe6, 0x0e, 0x82}}
	layerConnectV6 = windows.GUID{Data1: 0x4a72393b, Data2: 0x319f, Data3: 0x44bc, Data4: [8]byte{0x84, 0xc3, 0xba, 0x54, 0xdc, 0xb3, 0xb6, 0xb4}}
	condRemoteAddr = windows.GUID{Data1: 0xb235ae9a, Data2: 0x1d64, Data3: 0x49b8, Data4: [8]byte{0xa4, 0x4c, 0x5f, 0xf3, 0xd9, 0x09, 0x50, 0x45}}
	condRemotePort = windows.GUID{Data1: 0xc35a604d, Data2: 0xd22b, Data3: 0x4e1a, Data4: [8]byte{0x91, 0xb4, 0x68, 0xf6, 0x74, 0xee, 0x67, 0x4b}}
	condAppID      = windows.GUID{Data1: 0xd78e1e87, Data2: 0x8644, Data3: 0x4ea5, Data4: [8]byte{0x94, 0x37, 0xd8, 0x09, 0xec, 0xef, 0xc9, 0x71}}
	condFlags      = windows.GUID{Data1: 0x632ce23b, Data2: 0x5167, Data3: 0x435c, Data4: [8]byte{0x86, 0xd7, 0xe9, 0x03, 0x68, 0x4a, 0xa8, 0x0c}}
)

// call runs a WFP function. Pointers passed as uintptr are kept alive and
// in place for the call (as with LazyProc.Call itself).
//
//go:uintptrescapes
func call(p *windows.LazyProc, args ...uintptr) error {
	if err := p.Find(); err != nil {
		return err
	}
	r, _, _ := p.Call(args...)
	if r != 0 {
		return fmt.Errorf("%s: %w", p.Name, windows.Errno(r))
	}
	return nil
}

type guard struct{ engine uintptr }

func (g *guard) Close() error {
	if g.engine == 0 {
		return nil
	}
	err := call(procFwpmEngineClose0, g.engine) // the dynamic session's filters go with it
	g.engine = 0
	return err
}

func block(allow netip.Addr, programs []string) (Guard, error) {
	name, _ := windows.UTF16PtrFromString("LinkFusion DNS guard")
	desc, _ := windows.UTF16PtrFromString("Sends all DNS to LinkFusion while its virtual network interface is on; removed automatically when LinkFusion stops")
	session := fwpmSession0{
		displayData:          fwpmDisplayData0{name: name, description: desc},
		flags:                sessionFlagDynamic,
		txnWaitTimeoutInMSec: windows.INFINITE,
	}
	g := &guard{}
	if err := call(procFwpmEngineOpen0, 0, rpcCAuthnWinNT, 0, uintptr(unsafe.Pointer(&session)), uintptr(unsafe.Pointer(&g.engine))); err != nil {
		return nil, err
	}
	if err := g.install(name, desc, allow, programs); err != nil {
		g.Close()
		return nil, err
	}
	return g, nil
}

func (g *guard) install(name, desc *uint16, allow netip.Addr, programs []string) (err error) {
	if err := call(procFwpmTransactionBegin0, g.engine, 0); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			call(procFwpmTransactionAbort0, g.engine)
		}
	}()
	key, err := windows.GenerateGUID()
	if err != nil {
		return err
	}
	sub := fwpmSublayer0{subLayerKey: key, displayData: fwpmDisplayData0{name: name, description: desc}, weight: 0xffff}
	if err := call(procFwpmSubLayerAdd0, g.engine, uintptr(unsafe.Pointer(&sub)), 0); err != nil {
		return err
	}
	add := func(layer windows.GUID, weight uint8, action uint32, conds []fwpmFilterCondition0) error {
		f := fwpmFilter0{
			displayData:         fwpmDisplayData0{name: name, description: desc},
			layerKey:            layer,
			subLayerKey:         key,
			weight:              fwpValue0{typ: fwpUint8, value: uintptr(weight)},
			numFilterConditions: uint32(len(conds)),
			action:              fwpmAction0{typ: action},
		}
		if len(conds) > 0 {
			f.filterCondition = &conds[0]
		}
		var id uint64
		return call(procFwpmFilterAdd0, g.engine, uintptr(unsafe.Pointer(&f)), 0, uintptr(unsafe.Pointer(&id)))
	}
	port53 := fwpmFilterCondition0{fieldKey: condRemotePort, matchType: matchEqual, conditionValue: fwpValue0{typ: fwpUint16, value: 53}}
	loopback := fwpmFilterCondition0{fieldKey: condFlags, matchType: matchFlagsAllSet, conditionValue: fwpValue0{typ: fwpUint32, value: conditionFlagIsLoopback}}

	var appIDs []*fwpByteBlob
	defer func() {
		for _, a := range appIDs {
			p := unsafe.Pointer(a)
			procFwpmFreeMemory0.Call(uintptr(unsafe.Pointer(&p)))
		}
	}()
	for _, prog := range programs {
		p, err := windows.UTF16PtrFromString(prog)
		if err != nil {
			continue
		}
		var id *fwpByteBlob
		if call(procFwpmGetAppIdFromFileName0, uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&id))) == nil && id != nil {
			appIDs = append(appIDs, id)
		}
	}
	if len(appIDs) == 0 {
		return errors.New("cannot identify LinkFusion's own programs")
	}

	for _, layer := range []windows.GUID{layerConnectV4, layerConnectV6} {
		// LinkFusion itself: its per-network resolvers use those servers.
		for _, id := range appIDs {
			app := fwpmFilterCondition0{fieldKey: condAppID, matchType: matchEqual, conditionValue: fwpValue0{typ: fwpByteBlobType, value: uintptr(unsafe.Pointer(id))}}
			if err := add(layer, 15, actionPermit, []fwpmFilterCondition0{port53, app}); err != nil {
				return err
			}
		}
		// Local DNS (a resolver on this machine).
		if err := add(layer, 14, actionPermit, []fwpmFilterCondition0{port53, loopback}); err != nil {
			return err
		}
		// LinkFusion's DNS on the virtual interface.
		if layer == layerConnectV4 && allow.Is4() {
			a := allow.As4()
			addr := fwpmFilterCondition0{fieldKey: condRemoteAddr, matchType: matchEqual,
				conditionValue: fwpValue0{typ: fwpUint32, value: uintptr(uint32(a[0])<<24 | uint32(a[1])<<16 | uint32(a[2])<<8 | uint32(a[3]))}}
			if err := add(layer, 13, actionPermit, []fwpmFilterCondition0{port53, addr}); err != nil {
				return err
			}
		}
		// Everything else on port 53.
		if err := add(layer, 12, actionBlock, []fwpmFilterCondition0{port53}); err != nil {
			return err
		}
	}
	return call(procFwpmTransactionCommit0, g.engine)
}
