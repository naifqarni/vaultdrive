package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// The operator sets an organization's watermark from the panel, the same
// policy its administrators set in the web app (watermark.go): for a hosted
// customer who asked for it, or to lock it on so shares cannot turn it off.

func (a *adminAPI) watermarkRoutes(mux *http.ServeMux) {
	a.handle(mux, "GET /api/organizations/{id}/watermark", a.orgWatermarkAdmin)
	a.handle(mux, "PUT /api/organizations/{id}/watermark", a.setOrgWatermarkAdmin)
}

// orgWatermarkAdmin serves GET /api/organizations/{id}/watermark.
func (a *adminAPI) orgWatermarkAdmin(r *http.Request) (any, error) {
	id, _, err := a.orgName(r)
	if err != nil {
		return nil, err
	}
	_, p, ok, err := readWatermark(a.s.st.DB, wmScopeOrg, id)
	if err != nil {
		return nil, err
	}
	if !ok {
		p.Enabled = false
	}
	var shares int64
	if err := a.s.st.DB.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM watermark_policies w JOIN shares s ON w.scope='share' AND w.scope_id=s.id
		JOIN volumes v ON v.id=s.volume_id WHERE v.tenant_id=?`, id).Scan(&shares); err != nil {
		return nil, err
	}
	return J{"Policy": p, "Default": defaultWatermark(), "Set": ok, "ShareOverrides": shares}, nil
}

// setOrgWatermarkAdmin serves PUT /api/organizations/{id}/watermark.
func (a *adminAPI) setOrgWatermarkAdmin(r *http.Request) (any, error) {
	id, _, err := a.orgName(r)
	if err != nil {
		return nil, err
	}
	var req struct{ Policy watermarkPolicy }
	req.Policy = defaultWatermark()
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 16<<10)).Decode(&req); err != nil {
		return nil, adminErr(http.StatusBadRequest, "Invalid request")
	}
	if err := req.Policy.check(); err != nil {
		var ae *apiError
		if errors.As(err, &ae) {
			return nil, adminErr(http.StatusBadRequest, ae.Message)
		}
		return nil, err
	}
	data, err := json.Marshal(req.Policy)
	if err != nil {
		return nil, err
	}
	err = a.s.st.TxContext(r.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO watermark_policies(scope,scope_id,mode,data,updated,updated_by) VALUES(?,?,?,?,?,?)
			ON CONFLICT(scope,scope_id) DO UPDATE SET mode=excluded.mode, data=excluded.data, updated=excluded.updated, updated_by=excluded.updated_by`,
			wmScopeOrg, id, wmModeCustom, string(data), store.Now(), "operator")
		return err
	})
	if err != nil {
		return nil, err
	}
	a.record(r, id, "operator.org_watermark", "organization="+id+",enabled="+strconv.FormatBool(req.Policy.Enabled)+",locked="+strconv.FormatBool(req.Policy.Locked))
	return a.orgWatermarkAdmin(r)
}
