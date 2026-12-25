package eval

import (
	"encoding/json"
	"net/http"
)

// The eSpace client uses Reader.Call directly. The other clients speak HTTP,
// with only these three local endpoints wired to the same execution's reader.
func (r *Reader) upstreams(mux *http.ServeMux) {
	mux.HandleFunc("POST /core", func(w http.ResponseWriter, req *http.Request) {
		var msg struct {
			ID, Params json.RawMessage
			Method     string
		}
		if json.NewDecoder(http.MaxBytesReader(w, req.Body, 1<<20)).Decode(&msg) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if msg.Params == nil {
			msg.Params = json.RawMessage("[]")
		}
		raw, err := r.Query(Request{r.s.chainID, "core", msg.Method, msg.Params})
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": raw})
	})
	get := func(source, method string) http.HandlerFunc {
		return func(w http.ResponseWriter, req *http.Request) {
			args := map[string]string{}
			for name, values := range req.URL.Query() {
				if len(values) != 1 {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				args[name] = values[0]
			}
			params, _ := json.Marshal([]map[string]string{args})
			raw, err := r.Query(Request{r.s.chainID, source, method, params})
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(raw)
		}
	}
	mux.HandleFunc("GET /account/tokens", get("scan", "/account/tokens"))
	mux.HandleFunc("GET /quote", get("wallfreex", "quote"))
}
