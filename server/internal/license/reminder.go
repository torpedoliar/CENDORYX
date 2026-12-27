package license

// Package reminders are written by the License Server lifecycle and closed by the store's
// alert sweep, which finds a package in an alert summary by its short reference.

// ExpiryReminderDays are the ADR 0066 §7 thresholds in descending days before expiry.
var ExpiryReminderDays = []int{60, 30, 14, 7, 1}

// ShortPackageRef is how a package is named in alert summaries.
func ShortPackageRef(id string) string {
	if len(id) <= 13 {
		return id
	}
	return id[:8] + "..." + id[len(id)-4:]
}
