package server

import (
	"database/sql"
	"net/http"
	"reflect"
	"strconv"
)

// Metadata limits (security review, finding 9). Quota counts block bytes
// only, so without these an account could grow the database without bound
// through large fields or a very large number of links.

const (
	// maxFieldLength caps every string in a JSON request body. Names, hashes,
	// keys, key packets and signatures that clients send are a few KB at
	// most; an armored key is at most maxArmoredKeyLength.
	maxFieldLength = 64 << 10
	// defaultMaxLinks caps the links on one user's volumes.
	defaultMaxLinks = 1_000_000
)

// fieldLimits are the fields allowed to be longer than maxFieldLength.
var fieldLimits = map[string]int{
	// Extended attributes hold the block sizes of a file, about 8 bytes per
	// 4 MiB block before encryption: 1 MiB covers files of several hundred GB.
	"XAttr": 1 << 20,
	// Search data: extractMaxSize bytes, base64 encoded.
	"ExtractedData": 2 * extractMaxSize,
	// Encrypted Docs comments keep their own limit (docs_comments.go).
	"Content": maxCommentSize,
}

// checkLengths walks a decoded request body and refuses any string longer
// than its limit.
func checkLengths(v any) error {
	return walkLengths(reflect.ValueOf(v), "", 0)
}

// maxBodyDepth bounds how deep walkLengths follows a request body. A body
// nested deeper is refused rather than left unchecked, so nesting cannot
// smuggle an over-long string past the limits. Each JSON object or array
// level costs about two steps (the interface and the map or slice).
const maxBodyDepth = 64

func walkLengths(v reflect.Value, field string, depth int) error {
	if depth > maxBodyDepth {
		return errf(http.StatusUnprocessableEntity, codeInvalidValue, "The request is nested too deeply")
	}
	if !v.IsValid() {
		return nil
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			return walkLengths(v.Elem(), field, depth+1)
		}
	case reflect.String:
		limit, ok := fieldLimits[field]
		if !ok {
			limit = maxFieldLength
		}
		if v.Len() > limit {
			name := field
			if name == "" {
				name = "A field"
			}
			return errf(http.StatusUnprocessableEntity, codeInvalidValue, name+" is too long (at most "+strconv.Itoa(limit)+" bytes)")
		}
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.Uint8 {
			return nil // raw bytes are bounded by the body size
		}
		for i := 0; i < v.Len(); i++ {
			if err := walkLengths(v.Index(i), field, depth+1); err != nil {
				return err
			}
		}
	case reflect.Map:
		it := v.MapRange()
		for it.Next() {
			k := it.Key()
			name := field
			if k.Kind() == reflect.String {
				if k.Len() > maxFieldLength {
					return errf(http.StatusUnprocessableEntity, codeInvalidValue, "A field name is too long")
				}
				name = k.String()
			}
			if err := walkLengths(it.Value(), name, depth+1); err != nil {
				return err
			}
		}
	case reflect.Struct:
		t := v.Type()
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() && !f.Anonymous {
				continue
			}
			name := f.Name
			if f.Anonymous {
				name = field
			}
			if err := walkLengths(v.Field(i), name, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Server) maxLinks() int {
	if s.cfg.MaxLinks > 0 {
		return s.cfg.MaxLinks
	}
	return defaultMaxLinks
}

// checkLinkCap refuses to add n links to a volume whose owner already has
// maxLinks links on all their volumes. Trashed links and drafts count: both
// keep their metadata in the database.
func (s *Server) checkLinkCap(q querier, volumeID string, n int) error {
	var count int
	if err := q.QueryRow(`SELECT COUNT(*) FROM links WHERE volume_id IN
		(SELECT id FROM volumes WHERE user_id=(SELECT user_id FROM volumes WHERE id=?))`, volumeID).Scan(&count); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	}
	if count+n > s.maxLinks() {
		return errf(http.StatusUnprocessableEntity, codeInsufficientQuota, "Too many files and folders. Delete some to make room")
	}
	return nil
}
