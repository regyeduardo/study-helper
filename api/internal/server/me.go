package server

import (
	"database/sql"
	"net/http"
	"strings"
)

const (
	// spaceLimit: each account has up to 10 GB in the App; the app warns at 90% (FR-044).
	spaceLimit   = int64(10) << 30
	spaceWarning = 0.9
)

// me is who is signed in, whether a promo code is required, this device and the space.
func (srv *Server) me(w http.ResponseWriter, _ *http.Request, s *Session) {
	required := "1"
	_ = srv.read.QueryRow(`SELECT value FROM app_settings WHERE key = 'require_code'`).Scan(&required)
	// T210: the access token says only who it is; the name, the photo and the space are read here
	user := s.User
	if fresh, err := scanUser(srv.read.QueryRow(`SELECT `+userColumns+` FROM user u WHERE u.id = ?`, s.User.ID)); err == nil {
		user = fresh
	}
	// spec 005 & spec 008: hierarchy migration, Drive index migration and Google Drive refresh token state
	var hierarchyAt, driveMigratedAt sql.NullString
	_ = srv.read.QueryRow(`SELECT hierarchy_at, drive_index_migrated_at FROM user WHERE id = ?`, user.ID).Scan(&hierarchyAt, &driveMigratedAt)
	var scopes sql.NullString
	var needsReconnect int
	hasAuthRow := srv.read.QueryRow(`SELECT scopes, needs_reconnect FROM auth_google WHERE user_id = ?`, user.ID).Scan(&scopes, &needsReconnect) == nil
	hasGoogleDrive := hasAuthRow && strings.Contains(scopes.String, "drive.appdata") && needsReconnect == 0
	driveReconnectRequired := user.HasGoogle && !hasGoogleDrive
	writeJSON(w, http.StatusOK, map[string]any{
		"user": map[string]any{
			"id": user.ID, "email": user.Email, "name": nullable(user.Name.String, user.Name.Valid), "photoUrl": nullable(user.PhotoURL.String, user.PhotoURL.Valid),
			"status": user.Status, "appEnabled": user.AppEnabled, "admin": srv.adminOf(user), "deleteAt": user.DeleteAt,
			"hasPassword": user.HasPassword, "hasGoogle": user.HasGoogle, "hasGoogleDrive": hasGoogleDrive,
			"driveReconnectRequired": driveReconnectRequired, "driveIndexMigratedAt": nullable(driveMigratedAt.String, driveMigratedAt.Valid),
			"hierarchyAt": nullable(hierarchyAt.String, hierarchyAt.Valid),
		},
		"requireCode": required == "1" && !srv.adminOf(user),
		"device":      map[string]any{"id": s.DeviceID, "name": s.Device},
		"space":       map[string]any{"notes": user.NotesBytes, "media": user.MediaBytes, "shares": user.SharesBytes, "reserved": user.Reserved, "limit": spaceLimit, "warnAt": spaceWarning},
	})
}

func nullable(value string, valid bool) any {
	if !valid {
		return nil
	}
	return value
}
