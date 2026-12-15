package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"audiliberate/internal/audible"
)

// ImportAuthFile reads an audible-cli JSON file into the database.
func (s *Store) ImportAuthFile(path, marketplace string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var af audible.AuthFile
	if err := json.Unmarshal(raw, &af); err != nil {
		return fmt.Errorf("store: bad auth file: %w", err)
	}
	if marketplace == "" {
		marketplace = af.LocaleCode
	}
	return s.SaveAuth(&af, marketplace)
}

// SaveAuth upserts the auth record.
func (s *Store) SaveAuth(af *audible.AuthFile, marketplace string) error {
	if marketplace == "" {
		marketplace = af.LocaleCode
	}
	cookies, _ := json.Marshal(af.WebsiteCookies)
	_, err := s.db.Exec(`
		INSERT INTO auth(
			id, marketplace, locale_code, adp_token, device_private_key,
			access_token, refresh_token, expires, website_cookies, store_cookie,
			device_name, device_serial, device_type, customer_id, customer_name,
			activation_bytes, with_username, updated_at
		) VALUES(1,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			marketplace=excluded.marketplace,
			locale_code=excluded.locale_code,
			adp_token=excluded.adp_token,
			device_private_key=excluded.device_private_key,
			access_token=excluded.access_token,
			refresh_token=excluded.refresh_token,
			expires=excluded.expires,
			website_cookies=excluded.website_cookies,
			store_cookie=excluded.store_cookie,
			device_name=excluded.device_name,
			device_serial=excluded.device_serial,
			device_type=excluded.device_type,
			customer_id=excluded.customer_id,
			customer_name=excluded.customer_name,
			activation_bytes=excluded.activation_bytes,
			with_username=excluded.with_username,
			updated_at=excluded.updated_at`,
		marketplace, af.LocaleCode, af.ADPToken, af.DevicePrivateKey,
		af.AccessToken, af.RefreshToken, af.Expires, string(cookies),
		af.StoreAuthenticationCookie.Cookie,
		af.DeviceInfo.DeviceName, af.DeviceInfo.DeviceSerialNumber, af.DeviceInfo.DeviceType,
		af.CustomerInfo.UserID, af.CustomerInfo.Name, af.ActivationBytes,
		boolInt(af.WithUsername),
		time.Now().UTC().Format(time.RFC3339),
	)
	return err
}

// LoadAuth returns the stored auth record and marketplace.
func (s *Store) LoadAuth() (audible.AuthFile, string, error) {
	var (
		af           audible.AuthFile
		marketplace  string
		locale       sql.NullString
		adp          sql.NullString
		key          sql.NullString
		access       sql.NullString
		refresh      sql.NullString
		expires      sql.NullFloat64
		cookies      sql.NullString
		storeCookie  sql.NullString
		deviceName   sql.NullString
		serial       sql.NullString
		deviceType   sql.NullString
		customerID   sql.NullString
		customer     sql.NullString
		activation   sql.NullString
		withUsername sql.NullInt64
	)
	err := s.db.QueryRow(`SELECT marketplace, locale_code, adp_token, device_private_key,
		access_token, refresh_token, expires, website_cookies, store_cookie,
		device_name, device_serial, device_type, customer_id, customer_name,
		activation_bytes, with_username FROM auth WHERE id = 1`).Scan(
		&marketplace, &locale, &adp, &key, &access, &refresh, &expires,
		&cookies, &storeCookie, &deviceName, &serial, &deviceType,
		&customerID, &customer, &activation, &withUsername,
	)
	if err != nil {
		return af, "", err
	}
	af.LocaleCode = locale.String
	af.ADPToken = adp.String
	af.DevicePrivateKey = key.String
	af.AccessToken = access.String
	af.RefreshToken = refresh.String
	af.Expires = expires.Float64
	af.DeviceInfo.DeviceName = deviceName.String
	af.DeviceInfo.DeviceSerialNumber = serial.String
	af.DeviceInfo.DeviceType = deviceType.String
	af.CustomerInfo.UserID = customerID.String
	af.CustomerInfo.Name = customer.String
	af.ActivationBytes = activation.String
	af.WithUsername = withUsername.Int64 != 0
	af.StoreAuthenticationCookie.Cookie = storeCookie.String
	if cookies.String != "" {
		_ = json.Unmarshal([]byte(cookies.String), &af.WebsiteCookies)
	}
	return af, marketplace, nil
}

// HasAuth reports whether a device has been imported/registered.
func (s *Store) HasAuth() bool {
	var n int
	_ = s.db.QueryRow("SELECT COUNT(*) FROM auth").Scan(&n)
	return n > 0
}

// Auth returns an authenticated client source backed by the DB. Token/refresh
// changes are written back automatically.
func (s *Store) Auth() (*audible.Auth, error) {
	af, marketplace, err := s.LoadAuth()
	if err != nil {
		return nil, err
	}
	domain := ""
	if mp, ok := audible.Marketplaces[strings.ToLower(marketplace)]; ok {
		domain = mp.Domain
	}
	a, err := audible.AuthFromFile(af, domain)
	if err != nil {
		return nil, err
	}
	a.OnChange = func(updated audible.AuthFile) {
		_ = s.SaveAuth(&updated, marketplace)
	}
	return a, nil
}
