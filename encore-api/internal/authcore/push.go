package authcore

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/ThingsPanel/thingspanel-backend-community/pkg/relational"
	"github.com/google/uuid"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

type pushBinding struct {
	ID                                                             string `gorm:"primaryKey"`
	AppID, InstallationID, TenantID, UserID, Platform, SessionHash string
	CID                                                            string `gorm:"column:cid"`
	AuthVersion                                                    int64
	Active                                                         bool
	ExpiresAt, UpdatedAt                                           time.Time
}

type pushInput struct {
	AppID          string `json:"appId"`
	InstallationID string `json:"installationId"`
	CID            string `json:"pushId"`
	Platform       string `json:"deviceType"`
}

func validPushID(s string, max int) bool {
	return s != "" && len(s) <= max && !strings.ContainsAny(s, " ,\t\r\n\x00/\\")
}
func (p pushInput) valid(remove bool) bool {
	app := os.Getenv("APP_PUSH_APP_ID")
	if app == "" {
		app = "__UNI__71E31D5"
	}
	return validPushID(p.CID, 256) && (remove || (p.AppID == app && validPushID(p.InstallationID, 128) && (p.Platform == "ios" || p.Platform == "android")))
}

// PushDevice needs the exact human session, including when called with an API key.
func PushDevice(w http.ResponseWriter, r *http.Request, remove bool) {
	rt, err := Load()
	if err != nil || !Enabled() {
		reply(w, nil, ErrUnavailable)
		return
	}
	raw, err := Bearer(r)
	if err != nil {
		reply(w, nil, err)
		return
	}
	u, err := rt.Core.Check(r.Context(), raw)
	if err != nil {
		reply(w, nil, err)
		return
	}
	if u.Delegated || u.TenantID == "" {
		reply(w, nil, ErrForbidden)
		return
	}
	var p pushInput
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	if d.Decode(&p) != nil || d.Decode(new(any)) != io.EOF || !p.valid(remove) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 400, "message": "App device registration rejected"})
		return
	}
	id, err := rt.Core.savePush(r.Context(), raw, u, p, remove)
	if err != nil || remove {
		reply(w, nil, err)
		return
	}
	reply(w, map[string]string{"bindingId": id, "tenantId": u.TenantID, "userId": u.ID}, nil)
}

func (s *Service) savePush(ctx context.Context, raw string, u User, p pushInput, remove bool) (string, error) {
	a, ok := s.Accounts.(*SQLAccounts)
	if !ok || a.DB == nil {
		return "", ErrUnavailable
	}
	var dial gorm.Dialector = postgres.New(postgres.Config{Conn: a.DB})
	if a.Dialect == DialectMySQL {
		dial = mysql.New(mysql.Config{Conn: a.DB, SkipInitializeWithVersion: true})
	}
	db, err := gorm.Open(dial, &gorm.Config{DisableAutomaticPing: true, Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return "", ErrUnavailable
	}
	key := PushKey(raw)
	inactive := map[string]any{"active": false, "updated_at": time.Now()}
	db = db.WithContext(ctx)
	if remove {
		err = db.Table("app_push_devices").Where("tenant_id=? AND user_id=? AND cid=? AND session_hash=? AND active", u.TenantID, u.ID, p.CID, key).Updates(inactive).Error
		return "", err
	}
	// A logout either wins this check or removes the marker before fanout.
	n, err := s.Redis.Eval(ctx, `if redis.call('GET',KEYS[1])~='1' then return 0 end
 local ttl=math.min(redis.call('PTTL',KEYS[1]),tonumber(ARGV[1]))
 if ttl<=0 then return 0 end
 redis.call('SET',KEYS[2],'1','PX',ttl);return 1`, []string{raw, key}, time.Until(u.SessionExpiry).Milliseconds()).Int()
	if err != nil {
		return "", ErrUnavailable
	}
	if n != 1 {
		return "", ErrUnauthorized
	}
	id := uuid.NewString()
	err = db.Transaction(func(tx *gorm.DB) error {
		if e := relational.LockTx(ctx, tx, p.AppID+":cid:"+p.CID, p.AppID+":installation:"+p.InstallationID); e != nil {
			return e
		}
		var old struct{ ID string }
		e := tx.Table("app_push_devices").Select("id").Where("app_id=? AND installation_id=? AND cid=? AND tenant_id=? AND user_id=? AND session_hash=? AND active", p.AppID, p.InstallationID, p.CID, u.TenantID, u.ID, key).Take(&old).Error
		if e == nil {
			id = old.ID
			return nil
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		if e = tx.Table("app_push_devices").Where("app_id=? AND (cid=? OR installation_id=?) AND active", p.AppID, p.CID, p.InstallationID).Updates(inactive).Error; e != nil {
			return e
		}
		return tx.Table("app_push_devices").Create(&pushBinding{
			ID: id, AppID: p.AppID, InstallationID: p.InstallationID, CID: p.CID,
			TenantID: u.TenantID, UserID: u.ID, Platform: p.Platform, SessionHash: key,
			ExpiresAt: u.SessionExpiry, AuthVersion: u.Version, Active: true, UpdatedAt: time.Now(),
		}).Error
	})
	return id, err
}
