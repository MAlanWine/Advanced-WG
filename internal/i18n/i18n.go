// Package i18n provides a minimal two-language (English / Simplified Chinese) switch.
// English is the default. Strings are written inline as T("English", "中文").
package i18n

import (
	"strings"
	"sync/atomic"
)

const (
	EN = "en"
	ZH = "zh"
)

var zh atomic.Bool

// Normalize maps user input such as "zh-CN", "cn", "中文" to EN or ZH.
func Normalize(lang string) string {
	l := strings.ToLower(strings.TrimSpace(lang))
	if strings.HasPrefix(l, "zh") || l == "cn" || l == "中文" {
		return ZH
	}
	return EN
}

// SetLang sets the active language.
func SetLang(lang string) { zh.Store(Normalize(lang) == ZH) }

// Lang returns the active language code.
func Lang() string {
	if zh.Load() {
		return ZH
	}
	return EN
}

// IsZH reports whether Chinese is active.
func IsZH() bool { return zh.Load() }

// T returns the string for the active language.
func T(en, zhs string) string {
	if zh.Load() {
		return zhs
	}
	return en
}
