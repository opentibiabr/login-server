package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"time"

	mysqlDriver "github.com/go-sql-driver/mysql"
	"github.com/opentibiabr/login-server/src/logger"
)

// What happened to a renewal of a remembered game device. The website mails the account owner about every one of
// them, so the owner notices someone else using the device and can remove it. The keys are shared with the website.
const (
	// A fresh code was accepted and the device got a new token and a new expiry.
	trustedDeviceEventRenewed = "renewed"
	// The renewal came with a wrong code or with a code that was already used.
	trustedDeviceEventFailedCode = "failed_code"
	// The renewal came while the authenticator was blocked after too many wrong codes.
	trustedDeviceEventBlocked = "blocked"
	// The code was accepted but the device could not be renewed (removed meanwhile, devices disabled, or a write error).
	trustedDeviceEventRenewError = "renew_error"

	// The event is advice for the owner; it must never hold a login up.
	trustedDeviceEventTimeout = 2 * time.Second

	mysqlTableMissing = 1146
)

// recordTrustedDeviceEvent queues a renewal event for the website's security e-mail. It is best effort: any failure
// (an older database without the table, a missing grant, a slow database) is logged and the login goes on. It does not
// use the request context, so a client that disconnects right after a wrong code is still reported.
func recordTrustedDeviceEvent(db *sql.DB, accountID uint32, device trustedDeviceRef, event, clientIP string, now int64) {
	if db == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), trustedDeviceEventTimeout)
	defer cancel()
	var deviceID interface{}
	if device.id > 0 {
		deviceID = device.id
	}
	_, err := db.ExecContext(ctx, `INSERT INTO account_trusted_device_events
		(account_id, device_id, device_name, event, ip, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		accountID, deviceID, normalizeTrustedDeviceName(device.name), event, normalizeEventIP(clientIP), now)
	if err == nil {
		return
	}
	var mysqlErr *mysqlDriver.MySQLError
	if errors.As(err, &mysqlErr) && mysqlErr.Number == mysqlTableMissing {
		logger.Warn(fmt.Sprintf("Trusted device %s event for account %d not queued: run the website migration that creates account_trusted_device_events", event, accountID))
		return
	}
	logger.Warn(fmt.Sprintf("Trusted device %s event for account %d not queued: %v", event, accountID, err))
}

// normalizeEventIP keeps only a well-formed address, in its canonical text form (IPv4 dotted, IPv6 compressed).
func normalizeEventIP(clientIP string) string {
	ip := net.ParseIP(clientIP)
	if ip == nil {
		return ""
	}
	if ipv4 := ip.To4(); ipv4 != nil {
		return ipv4.String()
	}
	return ip.String()
}
