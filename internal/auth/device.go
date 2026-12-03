package auth

import (
	"regexp"
	"strings"
)

// Device OS values, as in the Session schema of api/openapi.yaml.
const (
	OSAndroid = "android"
	OSiOS     = "ios"
	OSMacOS   = "macos"
	OSWindows = "windows"
	OSLinux   = "linux"
	OSOther   = "other"
)

// DeviceOS classifies a User-Agent.
func DeviceOS(ua string) string {
	l := strings.ToLower(ua)
	switch {
	case l == "":
		return OSOther
	case strings.Contains(l, "android"):
		return OSAndroid
	case strings.Contains(l, "iphone"), strings.Contains(l, "ipad"), strings.Contains(l, "ipod"):
		return OSiOS
	case strings.Contains(l, "macintosh"), strings.Contains(l, "mac os x"):
		return OSMacOS
	case strings.Contains(l, "windows"):
		return OSWindows
	case strings.Contains(l, "linux"):
		return OSLinux
	}
	return OSOther
}

var (
	reAndroid = regexp.MustCompile(`(?i)Android\s+([\d.]+);\s*([^;)]+)`)
	reIOS     = regexp.MustCompile(`(?i)(iPhone|iPad|iPod).*?OS\s+([\d_]+)`)
	reWindows = regexp.MustCompile(`(?i)Windows NT\s+([\d.]+)`)
	reMac     = regexp.MustCompile(`(?i)Mac OS X\s+([\d_]+)`)
)

var windowsNames = map[string]string{"10.0": "10/11", "6.3": "8.1", "6.2": "8", "6.1": "7", "6.0": "Vista"}

// DeviceName turns a User-Agent into a short readable name, for example
// "Android 15 Pixel 9", "iPhone (iOS 17.0)", "Windows 10/11" or
// "macOS 10.15.7". It returns "" if nothing useful is found.
func DeviceName(ua string) string {
	if m := reAndroid.FindStringSubmatch(ua); m != nil {
		return clip("Android " + m[1] + " " + strings.TrimSpace(m[2]))
	}
	if m := reIOS.FindStringSubmatch(ua); m != nil {
		return m[1] + " (iOS " + strings.ReplaceAll(m[2], "_", ".") + ")"
	}
	if m := reWindows.FindStringSubmatch(ua); m != nil {
		name, ok := windowsNames[m[1]]
		if !ok {
			name = m[1]
		}
		return "Windows " + name
	}
	if m := reMac.FindStringSubmatch(ua); m != nil {
		return "macOS " + strings.ReplaceAll(m[1], "_", ".")
	}
	if DeviceOS(ua) == OSLinux {
		return "Linux PC"
	}
	return ""
}

func clip(s string) string {
	if len(s) > 100 {
		return s[:100]
	}
	return s
}
