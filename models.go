package main

import (
	"regexp"
	"strings"
)

// Local display labels checked against IPSW.me and DeviceKit. The app never
// sends hardware information to a lookup service. Names aren't access keys.
var phoneNames = map[string]string{
	"iPhone1,1": "iPhone", "iPhone1,2": "iPhone 3G", "iPhone2,1": "iPhone 3GS",
	"iPhone3,1": "iPhone 4", "iPhone3,2": "iPhone 4", "iPhone3,3": "iPhone 4",
	"iPhone4,1": "iPhone 4s",
	"iPhone5,1": "iPhone 5", "iPhone5,2": "iPhone 5",
	"iPhone5,3": "iPhone 5c", "iPhone5,4": "iPhone 5c",
	"iPhone6,1": "iPhone 5s", "iPhone6,2": "iPhone 5s",
	"iPhone7,1": "iPhone 6 Plus", "iPhone7,2": "iPhone 6",
	"iPhone8,1": "iPhone 6s", "iPhone8,2": "iPhone 6s Plus", "iPhone8,4": "iPhone SE（第 1 代）",
	"iPhone9,1": "iPhone 7", "iPhone9,3": "iPhone 7",
	"iPhone9,2": "iPhone 7 Plus", "iPhone9,4": "iPhone 7 Plus",
	"iPhone10,1": "iPhone 8", "iPhone10,4": "iPhone 8",
	"iPhone10,2": "iPhone 8 Plus", "iPhone10,5": "iPhone 8 Plus",
	"iPhone10,3": "iPhone X", "iPhone10,6": "iPhone X",
	"iPhone11,2": "iPhone XS", "iPhone11,8": "iPhone XR",
	"iPhone11,4": "iPhone XS Max", "iPhone11,6": "iPhone XS Max",
	"iPhone12,1": "iPhone 11", "iPhone12,3": "iPhone 11 Pro", "iPhone12,5": "iPhone 11 Pro Max",
	"iPhone12,8": "iPhone SE（第 2 代）",
	"iPhone13,1": "iPhone 12 mini", "iPhone13,2": "iPhone 12",
	"iPhone13,3": "iPhone 12 Pro", "iPhone13,4": "iPhone 12 Pro Max",
	"iPhone14,2": "iPhone 13 Pro", "iPhone14,3": "iPhone 13 Pro Max",
	"iPhone14,4": "iPhone 13 mini", "iPhone14,5": "iPhone 13", "iPhone14,6": "iPhone SE（第 3 代）",
	"iPhone14,7": "iPhone 14", "iPhone14,8": "iPhone 14 Plus",
	"iPhone15,2": "iPhone 14 Pro", "iPhone15,3": "iPhone 14 Pro Max",
	"iPhone15,4": "iPhone 15", "iPhone15,5": "iPhone 15 Plus",
	"iPhone16,1": "iPhone 15 Pro", "iPhone16,2": "iPhone 15 Pro Max",
	"iPhone17,1": "iPhone 16 Pro", "iPhone17,2": "iPhone 16 Pro Max",
	"iPhone17,3": "iPhone 16", "iPhone17,4": "iPhone 16 Plus", "iPhone17,5": "iPhone 16e",
	"iPhone18,1": "iPhone 17 Pro", "iPhone18,2": "iPhone 17 Pro Max",
	"iPhone18,3": "iPhone 17", "iPhone18,4": "iPhone Air", "iPhone18,5": "iPhone 17e",
	"iPhone19,2": "iPhone 18 Pro", "iPhone19,3": "iPhone 18 Pro Max",
	"iPhone19,7": "iPhone 18 Pro Max", "iPhone19,4": "iPhone Duo",
}

var (
	phoneProduct = regexp.MustCompile(`^iPhone[1-9][0-9]{0,2},[1-9][0-9]{0,2}$`)
	iosVersion   = regexp.MustCompile(`^[1-9][0-9]{0,2}(\.[0-9]{1,3}){1,3}$`)
	phoneID      = regexp.MustCompile(`^(?:[a-fA-F0-9]{40}|[a-fA-F0-9]{8}-?[a-fA-F0-9]{16})$`)
)

func phoneModel(product, class string) (string, bool) {
	if !phoneProduct.MatchString(product) || (class != "" && class != "iPhone") {
		return displayName(product), false
	}
	name, known := phoneNames[product]
	if !known {
		// A new identifier also needs positive device-class confirmation.
		return product, class == "iPhone"
	}
	return name + " (" + product + ")", true
}

// Some USB services omit the dash in the newer 8+16 format. Never compare
// partial IDs, or let two malformed IDs match each other.
func normalizedID(s string) string {
	if !phoneID.MatchString(s) {
		return ""
	}
	id := strings.ToUpper(strings.ReplaceAll(s, "-", ""))
	if strings.Trim(id, "0") == "" {
		return ""
	}
	return id
}
