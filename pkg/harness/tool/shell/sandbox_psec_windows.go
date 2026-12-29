//go:build windows

package shell

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unsafe"

	flatbuffers "github.com/google/flatbuffers/go"
	"golang.org/x/sys/windows"

	"github.com/adrianliechti/wingman-agent/internal/pathutil"
)

var (
	processModel = windows.NewLazySystemDLL("processmodel.dll")
	psecCreate   = processModel.NewProc("CreateProcessSecurityEnvironment")
	psecClose    = processModel.NewProc("CloseProcessSecurityEnvironment")
	psecQuery    = processModel.NewProc("QueryProcessSecurityEnvironmentSupport")
	psecVersion  = processModel.NewProc("IsProcessSecurityEnvironmentVersionSupported")
	apiSetCheck  = windows.NewLazySystemDLL("kernelbase.dll").NewProc("IsApiSetImplemented")
)

var checkNativeSandboxSupport = sync.OnceValue(func() error {
	if err := apiSetCheck.Find(); err != nil {
		return nativeSandboxUnavailable(err)
	}
	name, _ := windows.BytePtrFromString("api-win-appmodel-processmodel~securityenvironment")
	present, _, _ := apiSetCheck.Call(uintptr(unsafe.Pointer(name)))
	if present == 0 {
		return nativeSandboxUnavailable(fmt.Errorf("process security environment API set is absent"))
	}
	for _, proc := range []*windows.LazyProc{psecCreate, psecClose, psecQuery, psecVersion} {
		if err := proc.Find(); err != nil {
			return nativeSandboxUnavailable(err)
		}
	}
	var available byte
	var minor uint32
	hr, _, _ := psecVersion.Call(1, uintptr(unsafe.Pointer(&available)), uintptr(unsafe.Pointer(&minor)))
	if int32(hr) < 0 || available == 0 {
		return nativeSandboxUnavailable(fmt.Errorf("PSEC 1.0 is unavailable (HRESULT 0x%08x)", uint32(hr)))
	}
	var flags uint64
	hr, _, _ = psecQuery.Call(uintptr(unsafe.Pointer(&flags)))
	if int32(hr) < 0 || flags&1 == 0 {
		return nativeSandboxUnavailable(fmt.Errorf("native denied paths are unavailable (HRESULT 0x%08x)", uint32(hr)))
	}
	return nil
})

func nativeSandboxUnavailable(err error) error {
	return fmt.Errorf("native Windows sandbox is unavailable: %w; update Windows to a build with PSEC 1.0 and native denied paths", err)
}

type nativeFilesystemPolicy struct {
	ReadWrite []string
	ReadOnly  []string
	Deny      []string
	Network   bool
}

// A profile or volume can contain thousands of hardlinks. Resolve conflicts
// by path, retaining the original spelling for PSEC and stable cache keys.
type nativePathSet map[string]string

func (paths nativePathSet) add(path string) {
	paths[strings.ToUpper(path)] = path
}

func (paths nativePathSet) contains(path string) bool {
	_, ok := paths[strings.ToUpper(path)]
	return ok
}

func nativeSandboxPolicy(policy sandboxPolicy) (nativeFilesystemPolicy, error) {
	writes, reads, denied := nativePathSet{}, nativePathSet{}, nativePathSet{}
	for _, path := range policy.DenyRead {
		denied.add(canonicalPath(path))
	}
	for _, path := range policy.ReadOnly {
		reads.add(canonicalPath(path))
	}
	for _, root := range sandboxProtectedRoots(policy) {
		for _, path := range existingProtectedPaths(root) {
			reads.add(canonicalPath(path))
		}
	}
	sharedTemp := canonicalPath(os.TempDir())
	home, _ := os.UserHomeDir()
	if home != "" {
		home = canonicalPath(home)
	}
	var volume string
	var skip []string
	for _, path := range policy.WritableRoots {
		root := canonicalPath(path)
		if strings.EqualFold(root, sharedTemp) || reads.contains(root) || denied.contains(root) {
			continue
		}
		writes.add(root)
		if isWindowsDriveRoot(root) {
			volume = root
			children, err := sandboxVolumeWrites(root)
			if err != nil {
				return nativeFilesystemPolicy{}, err
			}
			for _, child := range children {
				writes.add(child)
			}
		}
		if strings.EqualFold(root, home) {
			// The live application profile contains locked files and caches,
			// including other processes' temporary files.
			appData := filepath.Join(root, "AppData")
			if info, err := os.Stat(appData); err == nil && info.IsDir() {
				skip = append(skip, canonicalPath(appData))
			}
		}
		if pathWithin(root, sharedTemp) {
			skip = append(skip, sharedTemp)
		}
	}
	for _, path := range skip {
		reads.add(path)
	}

	// Explicit protections win over writes. Default volume reads have the
	// lowest priority. Narrower grants remain carveouts inside their parents.
	for key := range reads {
		delete(writes, key)
	}
	for key := range denied {
		delete(writes, key)
	}
	for _, root := range writes {
		// Drive grants are nonrecursive. Each eligible child is a separate
		// grant and gets its own hardlink check.
		if root == volume {
			continue
		}
		broad := strings.EqualFold(root, home) || filepath.Dir(root) == volume
		if err := denySandboxHardlinks(root, skip, broad, denied); err != nil {
			return nativeFilesystemPolicy{}, fmt.Errorf("check sandbox hardlinks beneath %q: %w", root, err)
		}
	}
	volumeReads, err := sandboxVolumeReads()
	if err != nil {
		return nativeFilesystemPolicy{}, err
	}
	for _, path := range volumeReads {
		if !writes.contains(path) {
			reads.add(path)
		}
	}
	for key := range denied {
		delete(writes, key)
		delete(reads, key)
	}
	return nativeFilesystemPolicy{
		ReadWrite: slices.Sorted(maps.Values(writes)),
		ReadOnly:  slices.Sorted(maps.Values(reads)),
		Deny:      slices.Sorted(maps.Values(denied)),
		Network:   policy.Network,
	}, nil
}

// PSEC resolves junctions and blocks creation of outside hardlinks, but an
// existing hardlink can give a writable pathname to an outside or credential
// file. Deny multiply linked files in writable trees before the workload runs.
func denySandboxHardlinks(root string, skip []string, broad bool, denied nativePathSet) error {
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.IsDir() {
			if slices.ContainsFunc(skip, func(dir string) bool { return strings.EqualFold(dir, path) }) {
				return fs.SkipDir
			}
			return nil
		}
		if err == nil && entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		var linked bool
		if err == nil {
			linked, err = sandboxHasHardlinks(path)
		}
		// Profiles and drives can contain locked or inaccessible subtrees.
		// Deny the entire unchecked entry instead of allowing it uninspected.
		if err != nil && !broad {
			return err
		}
		if linked || err != nil {
			denied.add(path)
			if entry != nil && entry.IsDir() {
				return fs.SkipDir
			}
		}
		return nil
	})
}

func sandboxHasHardlinks(path string) (bool, error) {
	h, err := openSandboxPolicyPath(path, windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return false, err
	}
	return info.NumberOfLinks > 1, nil
}

// A PSEC write grant for a drive root does not cover its children. Enumerate
// fresh entries for writes, never promote the cached read grants: they include
// resolved junctions which can point outside the selected drive.
func sandboxVolumeWrites(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("enumerate sandbox write volume %q: %w", root, err)
	}
	// Do not turn a drive grant into a recursive grant for the operating
	// system, installed applications or all users' profiles.
	system := nativePathSet{}
	exclude := func(path string) {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return
		}
		first, _, _ := strings.Cut(rel, `\`)
		if first != "." && first != ".." {
			system.add(filepath.Join(root, first))
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		exclude(canonicalPath(home))
	}
	for _, folder := range []*windows.KNOWNFOLDERID{
		windows.FOLDERID_Windows, windows.FOLDERID_ProgramData, windows.FOLDERID_ProgramFiles,
		windows.FOLDERID_ProgramFilesX86, windows.FOLDERID_UserProfiles,
	} {
		if path, err := windows.KnownFolderPath(folder, windows.KF_FLAG_DONT_VERIFY); err == nil {
			exclude(path)
		}
	}
	var paths []string
	for _, entry := range entries {
		if !entry.IsDir() && !entry.Type().IsRegular() {
			continue
		}
		path := filepath.Join(root, entry.Name())
		if system.contains(path) {
			continue
		}
		resolved, err := pathutil.Resolve(path)
		if err != nil || !strings.EqualFold(resolved, path) {
			continue
		}
		// Only expand entries the user can write. FILE_WRITE_DATA on a
		// directory is FILE_ADD_FILE. OPEN_EXISTING never creates a file.
		h, err := openSandboxPolicyPath(path, windows.FILE_READ_ATTRIBUTES|windows.FILE_WRITE_DATA)
		if err != nil {
			continue
		}
		windows.CloseHandle(h)
		paths = append(paths, path)
	}
	return paths, nil
}

// Listing mapped network drives can take seconds, or tens of seconds when
// cold, so the volume expansion is reused for a while.
const sandboxVolumeReadsTTL = 5 * time.Minute

var sandboxVolumeCache struct {
	sync.Mutex
	paths []string
	at    time.Time
}

// sandboxVolumeReads lists the canonical drive roots and their currently
// accessible immediate children. PSEC volume-root grants are nonrecursive; as in Codex's
// native adapter, the children retain broad reads.
func sandboxVolumeReads() ([]string, error) {
	sandboxVolumeCache.Lock()
	defer sandboxVolumeCache.Unlock()
	if sandboxVolumeCache.paths != nil && time.Since(sandboxVolumeCache.at) < sandboxVolumeReadsTTL {
		return sandboxVolumeCache.paths, nil
	}
	drives, err := windows.GetLogicalDrives()
	if err != nil {
		return nil, fmt.Errorf("enumerate sandbox read volumes: %w", err)
	}
	paths := []string{}
	for i := range 26 {
		if drives&(1<<i) == 0 {
			continue
		}
		root := fmt.Sprintf("%c:\\", 'A'+i)
		entries, err := os.ReadDir(root)
		if err != nil {
			continue // Empty/removable/disconnected volumes are not required.
		}
		paths = append(paths, canonicalPath(root))
		for _, entry := range entries {
			path := filepath.Join(root, entry.Name())
			// The OS rejects grants for inaccessible objects. Only implicit read
			// grants may be skipped; explicit writes and denies fail at creation.
			h, err := openSandboxPolicyPath(path, windows.FILE_READ_ATTRIBUTES)
			if err != nil {
				continue
			}
			windows.CloseHandle(h)
			paths = append(paths, canonicalPath(path))
		}
	}
	sandboxVolumeCache.paths, sandboxVolumeCache.at = paths, time.Now()
	return paths, nil
}

// invalidateSandboxVolumeReads drops the cached volume reads and idle cached
// environments, and reports whether anything was cached.
func invalidateSandboxVolumeReads() bool {
	sandboxVolumeCache.Lock()
	cached := sandboxVolumeCache.paths != nil
	sandboxVolumeCache.paths = nil
	sandboxVolumeCache.Unlock()
	invalidateSandboxEnvironments()
	return cached
}

func openSandboxPolicyPath(path string, access uint32) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	return windows.CreateFile(p, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
}

func createNativeSandboxEnvironment(policy nativeFilesystemPolicy) (windows.Handle, error) {
	buf := encodeNativeSandboxPolicy(policy)
	var environment windows.Handle
	hr, _, _ := psecCreate.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0, uintptr(unsafe.Pointer(&environment)))
	runtime.KeepAlive(buf)
	if int32(hr) < 0 {
		return 0, fmt.Errorf("create native Windows sandbox: HRESULT 0x%08x", uint32(hr))
	}
	if environment == 0 || environment == windows.InvalidHandle {
		return 0, fmt.Errorf("create native Windows sandbox returned an invalid environment")
	}
	return environment, nil
}

func closeNativeSandboxEnvironment(environment windows.Handle) {
	psecClose.Call(uintptr(environment))
}

// Encode the PSEC 1.0 subset of the pinned Microsoft schema in psec/.
// Slots and defaults come directly from that schema. Version 1.1 additions
// (fs_enumerate and ingress) are deliberately omitted for 1.0 hosts.
// This small writer uses the pinned FlatBuffers runtime, with OS parsing and
// enforcement tested end to end; it does not implement its own wire format.
func encodeNativeSandboxPolicy(policy nativeFilesystemPolicy) []byte {
	b := flatbuffers.NewBuilder(1024)
	vector := func(paths []string) flatbuffers.UOffsetT {
		if len(paths) == 0 {
			return 0
		}
		offsets := make([]flatbuffers.UOffsetT, len(paths))
		for i, path := range paths {
			offsets[i] = b.CreateString(path)
		}
		b.StartVector(4, len(paths), 4)
		for _, offset := range slices.Backward(offsets) {
			b.PrependUOffsetT(offset)
		}
		return b.EndVector(len(paths))
	}
	rw, ro, deny := vector(policy.ReadWrite), vector(policy.ReadOnly), vector(policy.Deny)
	capabilities := "registryRead"
	var loopback flatbuffers.UOffsetT
	if policy.Network {
		capabilities += ",internetClient,privateNetworkClientServer,networkLoopback"
		loopback = b.CreateString("MXC-Loopback")
	}
	caps := b.CreateString(capabilities)
	b.StartObject(3) // EndpointPolicy: default_action, allow, deny
	if policy.Network {
		b.PrependInt8Slot(0, 1, 0) // FilterAction.allow
	}
	egress := b.EndObject()
	b.StartObject(4) // NetworkPolicy: proxy, egress, peer, ingress
	b.PrependUOffsetTSlot(1, egress, 0)
	b.PrependUOffsetTSlot(2, loopback, 0)
	network := b.EndObject()
	b.StartObject(9) // ProcessSecurityEnvironment; append-only schema slots
	b.PrependUOffsetTSlot(1, caps, 0)
	b.PrependUint64Slot(3, uint64(sandboxUIRestrictions), 0)
	b.PrependUOffsetTSlot(4, rw, 0)
	b.PrependUOffsetTSlot(5, ro, 0)
	b.PrependUOffsetTSlot(6, deny, 0)
	b.PrependUOffsetTSlot(7, network, 0)
	// SchemaVersion is an inline struct { major:uint16, minor:uint16 }.
	b.Prep(2, 4)
	b.PrependUint16(0)
	b.PrependUint16(1)
	b.PrependStructSlot(0, b.Offset(), 0)
	root := b.EndObject()
	b.FinishWithFileIdentifier(root, []byte("PSEC"))
	return b.FinishedBytes()
}
