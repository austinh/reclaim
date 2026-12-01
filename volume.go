package main

/*
#cgo LDFLAGS: -framework CoreFoundation
#include <CoreFoundation/CoreFoundation.h>
#include <stdlib.h>
#include <string.h>

static long long volumeCapacity(const char *path, int important) {
	CFURLRef url = CFURLCreateFromFileSystemRepresentation(NULL, (const UInt8 *)path, strlen(path), true);
	if (!url) return -1;
	CFStringRef key = important ? kCFURLVolumeAvailableCapacityForImportantUsageKey
	                            : kCFURLVolumeAvailableCapacityForOpportunisticUsageKey;
	CFTypeRef n = NULL;
	long long v = -1;
	if (CFURLCopyResourcePropertyForKey(url, key, &n, NULL) && n) {
		CFNumberGetValue((CFNumberRef)n, kCFNumberLongLongType, &v);
		CFRelease(n);
	}
	CFRelease(url);
	return v;
}
*/
import "C"

import (
	"bytes"
	"encoding/json"
	"errors"
	"os/exec"
	"unsafe"
)

// importantFree is what macOS will make available for user-initiated writes:
// free space plus purgeable (evictable iCloud files, local snapshots, system caches).
func importantFree(path string) int64 {
	cs := C.CString(path)
	defer C.free(unsafe.Pointer(cs))
	return int64(C.volumeCapacity(cs, 1))
}

type volInfo struct {
	dev, name string
	roles     []string
	inUse     int64
	snapshots []string
}

type containerInfo struct {
	ref           string
	ceiling, free int64
	vols          []volInfo
}

func plistJSON(args ...string) (map[string]any, error) {
	out, err := exec.Command(args[0], args[1:]...).Output()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("plutil", "-convert", "json", "-o", "-", "-")
	cmd.Stdin = bytes.NewReader(out)
	js, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var m map[string]any
	return m, json.Unmarshal(js, &m)
}

func num(v any) int64 {
	f, _ := v.(float64)
	return int64(f)
}

func readContainer(mount string) (containerInfo, error) {
	info, err := plistJSON("diskutil", "info", "-plist", mount)
	if err != nil {
		return containerInfo{}, err
	}
	ref, _ := info["APFSContainerReference"].(string)
	list, err := plistJSON("diskutil", "apfs", "list", "-plist")
	if err != nil {
		return containerInfo{}, err
	}
	cs, _ := list["Containers"].([]any)
	for _, ci := range cs {
		c, _ := ci.(map[string]any)
		if c["ContainerReference"] != ref {
			continue
		}
		out := containerInfo{ref: ref, ceiling: num(c["CapacityCeiling"]), free: num(c["CapacityFree"])}
		vs, _ := c["Volumes"].([]any)
		for _, vi := range vs {
			v, _ := vi.(map[string]any)
			vol := volInfo{inUse: num(v["CapacityInUse"])}
			vol.dev, _ = v["DeviceIdentifier"].(string)
			vol.name, _ = v["Name"].(string)
			rs, _ := v["Roles"].([]any)
			for _, r := range rs {
				if s, ok := r.(string); ok {
					vol.roles = append(vol.roles, s)
				}
			}
			if snaps, err := plistJSON("diskutil", "apfs", "listSnapshots", "-plist", vol.dev); err == nil {
				ss, _ := snaps["Snapshots"].([]any)
				for _, si := range ss {
					s, _ := si.(map[string]any)
					if name, ok := s["SnapshotName"].(string); ok {
						vol.snapshots = append(vol.snapshots, name)
					}
				}
			}
			out.vols = append(out.vols, vol)
		}
		return out, nil
	}
	return containerInfo{}, errors.New("container " + ref + " not found in diskutil apfs list")
}

func (v volInfo) role() string {
	if len(v.roles) == 0 {
		return ""
	}
	return v.roles[0]
}
