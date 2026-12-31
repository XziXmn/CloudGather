package api

import "net/http"

// requireMethod checks r.Method against allowed methods and writes 405 on mismatch.
func requireMethod(w http.ResponseWriter, r *http.Request, methods ...string) bool {
	for _, m := range methods {
		if r.Method == m {
			return true
		}
	}
	w.WriteHeader(http.StatusMethodNotAllowed)
	return false
}

// decodeJSON decodes a required JSON body and writes a 4xx/413 response on failure.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := readJSON(r, dst); err != nil {
		writeResult(w, nil, err)
		return false
	}
	return true
}

// decodeJSONOptional decodes an optional JSON body and writes a 4xx/413 response on failure.
func decodeJSONOptional(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := readJSONOptional(r, dst); err != nil {
		writeResult(w, nil, err)
		return false
	}
	return true
}
