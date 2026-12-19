package automation

import (
	"context"
	"encore.app/l1-access/authn"
	"encore.dev/beta/errs"
)

//encore:api auth method=GET path=/v1/notification-failures
func (s *Service) ListNotificationFailures(ctx context.Context, p *FailurePage) (*NotificationFailures, error) {
	tenant, err := mustTenant()
	if err != nil {
		return nil, err
	}
	if !canReadFailures(authn.CurrentData()) {
		return nil, &errs.Error{Code: errs.PermissionDenied, Message: "无权查看通知记录"}
	}
	if p.Offset < 0 {
		return nil, &errs.Error{Code: errs.InvalidArgument, Message: "invalid offset"}
	}
	rt, err := s.rtOrErr()
	if err != nil {
		return nil, err
	}
	st := rt.Store()
	rows, err := st.DB.QueryContext(ctx, failureQuery(st.MySQL), tenant, p.Offset)
	failure := &errs.Error{Code: errs.Internal, Message: "无法读取通知失败记录"}
	if err != nil {
		return nil, failure
	}
	defer rows.Close()
	out := &NotificationFailures{Items: []NotificationFailure{}}
	for rows.Next() {
		var f NotificationFailure
		var run, scope string
		var resolution, missing bool
		if rows.Scan(&f.ID, &f.CreatedAt, &run, &scope, &resolution, &missing, &out.Total) != nil {
			return nil, failure
		}
		f.describe(run, scope, resolution, missing)
		out.Items = append(out.Items, f)
	}
	if rows.Err() != nil {
		return nil, failure
	}
	return out, nil
}
