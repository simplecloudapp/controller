package util

import (
	"fmt"
	"strconv"
	"strings"
)

// FormatServerName returns a server's cloud name, the name it goes by in its
// logs and metrics: "<group>-<numerical_id>" for a group server, the
// persistent server's name, or "server-<numerical_id>" when its owner is
// unknown. Servers have no name column of their own.
func FormatServerName(groupName string, persistentServerName string, numericalID int32) string {
	switch {
	case groupName != "":
		return FormatGroupServerName(groupName, numericalID)
	case persistentServerName != "":
		return persistentServerName
	default:
		return fmt.Sprintf("server-%d", numericalID)
	}
}

// FormatGroupServerName returns the cloud name of a group's server:
// "<group>-<numerical_id>".
func FormatGroupServerName(groupName string, numericalID int32) string {
	return fmt.Sprintf("%s-%d", groupName, numericalID)
}

// ParseGroupServerName reverses FormatGroupServerName: it splits name at its
// last "-" into the group name and the numerical ID. ok is false when name is
// not in that format.
func ParseGroupServerName(name string) (groupName string, numericalID int32, ok bool) {
	separatorIndex := strings.LastIndex(name, "-")
	if separatorIndex <= 0 {
		return "", 0, false
	}
	groupName = name[:separatorIndex]
	suffix := name[separatorIndex+1:]
	parsedID, err := strconv.ParseInt(suffix, 10, 32)
	if err != nil {
		return "", 0, false
	}
	numericalID = int32(parsedID)

	// ParseInt also accepts forms FormatGroupServerName never produces, such
	// as "+1" and "01".
	formattedName := FormatGroupServerName(groupName, numericalID)
	if formattedName != name {
		return "", 0, false
	}
	return groupName, numericalID, true
}
