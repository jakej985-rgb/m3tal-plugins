package main

import (
	"regexp"
	"strings"
	"time"
)

var nonAlnumDashRe = regexp.MustCompile(`[^a-z0-9._:-]+`)

func isPlaceholderIdentifier(raw string) bool {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "" {
		return true
	}
	switch norm {
	case "none", "n/a", "na", "unknown", "to be filled by o.e.m.", "default string", "not specified":
		return true
	}
	trimmedZeros := strings.Trim(norm, "0:-_ ")
	return trimmedZeros == ""
}

func sanitizeIdentityToken(raw string) string {
	norm := strings.ToLower(strings.TrimSpace(raw))
	norm = strings.ReplaceAll(norm, " ", "_")
	norm = nonAlnumDashRe.ReplaceAllString(norm, "")
	return strings.Trim(norm, "._:-")
}

// resolveStableIdentity computes a device-path-independent identifier from hardware identifiers.
// It prefers NVMe EUI-64/NGUID, then WWN, then normalized model+serial, and preserves an
// unresolved state when no reliable hardware identifier is present.
func resolveStableIdentity(d DiscoveredDrive) (identity string, basis string) {
	if d.Protocol == ProtocolNVMe {
		if !isPlaceholderIdentifier(d.EUI64) {
			if tok := sanitizeIdentityToken(d.EUI64); tok != "" {
				return "nvme-eui:" + tok, "nvme_eui64"
			}
		}
		if !isPlaceholderIdentifier(d.NGUID) {
			if tok := sanitizeIdentityToken(d.NGUID); tok != "" {
				return "nvme-nguid:" + tok, "nvme_nguid"
			}
		}
	}
	if !isPlaceholderIdentifier(d.WWN) {
		if tok := sanitizeIdentityToken(d.WWN); tok != "" {
			return "wwn:" + tok, "wwn"
		}
	}
	if !isPlaceholderIdentifier(d.Serial) {
		ser := sanitizeIdentityToken(d.Serial)
		mod := sanitizeIdentityToken(d.Model)
		if ser != "" {
			if mod != "" {
				return d.Protocol + ":" + mod + ":" + ser, "model_serial"
			}
			return d.Protocol + ":serial:" + ser, "serial"
		}
	}
	return "unresolved:" + d.KernelName, "unresolved"
}

// reconcileDriveIdentities detects duplicate identities within a single discovery pass so
// ambiguous hardware identifiers are never silently merged.
func reconcileDriveIdentities(drives []DiscoveredDrive, firstSeenMap map[string]string, now time.Time) []DiscoveredDrive {
	counts := make(map[string]int, len(drives))
	for i := range drives {
		id, basis := resolveStableIdentity(drives[i])
		drives[i].Identity = id
		drives[i].IdentityBasis = basis
		if basis != "unresolved" {
			counts[id]++
		}
	}

	nowStr := now.UTC().Format(time.RFC3339)
	for i := range drives {
		if drives[i].IdentityBasis != "unresolved" && counts[drives[i].Identity] > 1 {
			drives[i].IdentityAmbiguous = true
			drives[i].Identity = "ambiguous:" + drives[i].Identity + "@" + drives[i].KernelName
			drives[i].IdentityBasis = "ambiguous"
		}
		if fs, ok := firstSeenMap[drives[i].Identity]; ok && fs != "" {
			drives[i].FirstSeen = fs
		} else {
			drives[i].FirstSeen = nowStr
			firstSeenMap[drives[i].Identity] = nowStr
		}
		drives[i].LastSeen = nowStr
	}
	return drives
}
