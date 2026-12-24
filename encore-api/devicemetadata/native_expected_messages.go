package devicemetadata

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

	"encore.app/internal/nativehttp"
	"encore.app/internal/tenantidentity"
	"encore.dev"
	"encore.dev/beta/errs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The snapshot reader must remain read-only. Use a separate, least-privileged role.
var expectedPool = sync.OnceValues(func() (*pgxpool.Pool, error) {
	dsn := os.Getenv("TP_EXPECTED_MESSAGES_POSTGRES_DSN")
	if dsn == "" {
		return nil, errors.New("expected message storage is not configured")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = 4
	return pgxpool.NewWithConfig(context.Background(), cfg)
})

type expectedPage struct {
	Items    []json.RawMessage `json:"items"`
	Total    int64             `json:"total"`
	Page     int               `json:"page"`
	PageSize int               `json:"pageSize"`
}

func listExpected(ctx context.Context, tx pgx.Tx, tenant, device string, q url.Values) (expectedPage, error) {
	page, size, err := normalizeDeviceGroupPagination(q.Get("page"), q.Get("pageSize"))
	if err != nil {
		return expectedPage{}, err
	}
	result := expectedPage{Items: []json.RawMessage{}, Page: page, PageSize: size}
	const filter = ` FROM public.expected_datas WHERE tenant_id=$1 AND device_id=$2
 AND ($3::text IS NULL OR label=$3) AND ($4::text IS NULL OR send_type=$4) AND ($5::text IS NULL OR status=$5)`
	args := []any{tenant, device}
	for _, k := range []string{"label", "sendType", "status"} {
		if q.Has(k) {
			args = append(args, q.Get(k))
		} else {
			args = append(args, nil)
		}
	}
	if err := tx.QueryRow(ctx, "SELECT count(*)"+filter, args...).Scan(&result.Total); err != nil {
		return result, err
	}
	if int64(page-1) > result.Total/int64(size) {
		if queuedCommand {
			_, err = cancelNativeDeviceCommand(ctx, identity, id, message, newID(), []byte(`{"reason":"Cancelled from expected messages"}`), rid)
			return nil, err
		}
		return result, nil
	}
	rows, err := tx.Query(ctx, `SELECT json_build_object('id',id,'sendType',send_type,'payload',payload,'createdAt',created_at,
 'sendTime',send_time,'status',status,'message',message,'expiryTime',expiry_time,'label',label)`+filter+
		" ORDER BY created_at DESC,id DESC LIMIT $6 OFFSET $7", append(args, size, (page-1)*size)...)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var item json.RawMessage
		if err := rows.Scan(&item); err != nil {
			return result, err
		}
		result.Items = append(result.Items, item)
	}
	return result, rows.Err()
}

func cancelExpected(ctx context.Context, tx pgx.Tx, tenant, device, id string) error {
	args := []any{tenant, device, id}
	const scope = " WHERE tenant_id=$1 AND device_id=$2 AND id=$3"
	var status string
	err := tx.QueryRow(ctx, "SELECT status FROM public.expected_datas"+scope+" FOR UPDATE", args...).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return &errs.Error{Code: errs.NotFound, Message: "expected message not found"}
	}
	if err != nil {
		return err
	}
	if status != "pending" {
		return nativeCommandConflict("only pending messages can be cancelled")
	}
	tag, err := tx.Exec(ctx, "DELETE FROM public.expected_datas"+scope+" AND status='pending'", args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return nativeCommandConflict("message changed during cancellation")
	}
	var hasContext bool
	if err := tx.QueryRow(ctx, "SELECT to_regclass('public.broker_expected_context') IS NOT NULL").Scan(&hasContext); err != nil {
		return err
	}
	if hasContext {
		_, err = tx.Exec(ctx, "DELETE FROM public.broker_expected_context WHERE tenant_id=$1 AND device_id=$2 AND expected_id=$3", args...)
	}
	return err
}

func expectedRequest(r *http.Request, write bool, rid string) (any, error) {
	identity, err := currentNativeDeviceControlIdentity()
	if err != nil {
		return nil, err
	}
	raw, err := mustRawTenantID()
	if err != nil || tenantidentity.NormalizePrincipalID(raw) != identity.tenantID {
		return nil, &errs.Error{Code: errs.PermissionDenied, Message: "tenant required"}
	}
	params := encore.CurrentRequest().PathParams
	id, err := nativeReadUUID(params.Get("deviceID"))
	if err != nil {
		return nil, err
	}
	keys := []string{"page", "pageSize", "label", "sendType", "status"}
	var message string
	opts := pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}
	if write {
		keys = nil
		message, err = nativeReadUUID(params.Get("messageID"))
		if err != nil {
			return nil, err
		}
		opts = pgx.TxOptions{}
	}
	q, err := parseNativeReadValues(r, keys)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	device, err := loadRuntimeDeviceID(ctx, identity.nativeDeviceReadIdentity, id)
	if err != nil {
		return nil, err
	}
	pool, err := expectedPool()
	if err != nil {
		return nil, runtimeUpstreamError(err)
	}
	var result any
	var queuedCommand bool
	err = pgx.BeginTxFunc(ctx, pool, opts, func(tx pgx.Tx) error {
		var ok bool
		if e := tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM public.devices WHERE tenant_id=$1 AND id=$2)", raw, device).Scan(&ok); e != nil {
			return e
		}
		if !ok {
			return &errs.Error{Code: errs.NotFound, Message: "device not found"}
		}
		if write {
			// Native offline commands use the execution ID as queue ID. Release
			// the queue connection before taking the execution lock in cancellation.
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM public.expected_datas
 WHERE tenant_id=$1 AND device_id=$2 AND id=$3 AND send_type='command')`, raw, device, message).Scan(&queuedCommand); err != nil || queuedCommand {
				return err
			}
			return cancelExpected(ctx, tx, raw, device, message)
		}
		page, e := listExpected(ctx, tx, raw, device, q)
		result = page
		return e
	})
	if err != nil {
		var problem *errs.Error
		if errors.As(err, &problem) {
			return nil, problem
		}
		return nil, runtimeUpstreamError(err)
	}
	if queuedCommand {
		_, err = cancelNativeDeviceCommand(ctx, identity, id, message, newID(), []byte(`{"reason":"Cancelled from expected messages"}`), rid)
		return nil, err
	}
	return result, nil
}

//encore:api auth raw method=GET path=/api/v2/devices/:deviceID/expected-messages
func (s *Service) ListExpectedMessages(w http.ResponseWriter, r *http.Request) {
	rid := newID()
	page, err := expectedRequest(r, false, rid)
	if err != nil {
		nativehttp.WriteProblem(w, rid, r.URL.Path, err, 0, true)
		return
	}
	nativehttp.WriteJSON(w, rid, r.URL.Path, 200, "", map[string]any{"data": page, "meta": RequestMeta{RequestID: rid}})
}

//encore:api auth raw method=DELETE path=/api/v2/devices/:deviceID/expected-messages/:messageID
func (s *Service) CancelExpectedMessage(w http.ResponseWriter, r *http.Request) {
	rid := newID()
	if _, err := expectedRequest(r, true, rid); err != nil {
		nativehttp.WriteProblem(w, rid, r.URL.Path, err, 0, false)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
