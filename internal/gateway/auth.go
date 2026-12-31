package gateway

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/argon2"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"
)

type User struct {
	ID       string `json:"id,omitempty"`
	Name     string `json:"name,omitempty"`
	Password string `json:"password,omitempty"`
	Role     string `json:"role,omitempty"`
	Scope    string `json:"scope,omitempty"`
	Active   *bool  `json:"active,omitempty"`
}
type Key struct {
	ID      string     `json:"id,omitempty"`
	Name    string     `json:"name,omitempty"`
	Scopes  []string   `json:"scopes,omitempty"`
	Expires time.Time  `json:"expires"`
	Revoked *time.Time `json:"revoked,omitempty"`
	Secret  string     `json:"secret,omitempty"`
}

func token() string          { var b [32]byte; rand.Read(b[:]); return hex.EncodeToString(b[:]) }
func digest(v string) []byte { d := sha256.Sum256([]byte(v)); return d[:] }
func password(p, s string) string {
	return s + ":" + hex.EncodeToString(argon2.IDKey([]byte(p), []byte(s), 2, 32*1024, 1, 32))
}
func validUser(u User) bool {
	return idRE.MatchString(u.Name) && len(u.Password) >= 12 && len(u.Password) <= 256 && slices.Contains([]string{"admin", "operator", "viewer"}, u.Role) && (u.Role != "operator" || idRE.MatchString(u.Scope))
}
func addUser(ctx context.Context, tx pgx.Tx, u User) error {
	if !validUser(u) {
		return bad("invalid user, role, scope or password length")
	}
	if _, e := tx.Exec(ctx, "insert into users(id,name,password) values($1,$2,$3)", u.ID, u.Name, password(u.Password, token()[:32])); e != nil {
		return e
	}
	_, e := tx.Exec(ctx, "insert into user_roles values($1,$2,$3)", u.ID, u.Role, u.Scope)
	return e
}
func Bootstrap(ctx context.Context, p *pgxpool.Pool, name, pass string) error {
	return pgx.BeginFunc(ctx, p, func(tx pgx.Tx) error {
		if _, e := tx.Exec(ctx, "lock table users in exclusive mode"); e != nil {
			return e
		}
		var exists bool
		if e := tx.QueryRow(ctx, "select exists(select from users)").Scan(&exists); e != nil {
			return e
		}
		if exists {
			return errors.New("already bootstrapped")
		}
		u := User{ID: token()[:24], Name: name, Password: pass, Role: "admin"}
		if e := addUser(ctx, tx, u); e != nil {
			return e
		}
		return audit(ctx, tx, u.ID, "bootstrap", u.ID, 0, "cli")
	})
}
func decode(r *http.Request, v any) error {
	t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if t != "application/json" {
		return statusError{415, "expected application/json"}
	}
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	var raw json.RawMessage
	if e := d.Decode(&raw); e != nil {
		var large *http.MaxBytesError
		if errors.As(e, &large) {
			return statusError{413, "body too large"}
		}
		return bad("invalid JSON or unknown field")
	}
	if len(raw) == 0 || raw[0] != '{' {
		return bad("expected JSON object")
	}
	reader := json.NewDecoder(strings.NewReader(string(raw)))
	reader.DisallowUnknownFields()
	if reader.Decode(v) != nil {
		return bad("invalid JSON or unknown field")
	}
	if d.Decode(new(any)) != io.EOF {
		return bad("expected one JSON value")
	}
	return nil
}

const userSQL = "select u.id,u.name,r.role,r.scope,u.active from users u join user_roles r on r.user_id=u.id "

func scanUser(row pgx.Row) (u User, e error) {
	e = row.Scan(&u.ID, &u.Name, &u.Role, &u.Scope, &u.Active)
	return
}
func cookie(r *http.Request, k string) string {
	c, e := r.Cookie("nf_" + k)
	if e != nil {
		return ""
	}
	return c.Value
}
func (g *Gateway) session(r *http.Request) (User, error) {
	u, e := scanUser(g.db.QueryRow(r.Context(), userSQL+" join sessions s on s.user_id=u.id where u.active and s.access=$1 and not s.used and s.expires>now()", digest(cookie(r, "access"))))
	if e == pgx.ErrNoRows {
		return u, unauthorized
	}
	return u, e
}
func (g *Gateway) auth(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	op := r.PathValue("op")
	if op != "login" && op != "refresh" && op != "logout" {
		return missing
	}
	if !g.attempt(ip(r)) {
		return statusError{429, "try again later"}
	}
	var u User
	var hash string
	if op == "login" {
		var in struct{ Name, Password string }
		if e := decode(r, &in); e != nil {
			return e
		}
		select {
		case g.hashing <- true:
			defer func() { <-g.hashing }()
		default:
			return unavailable
		}
		e := g.db.QueryRow(ctx, "select id,password from users where name=$1 and active", in.Name).Scan(&u.ID, &hash)
		if e != nil && e != pgx.ErrNoRows {
			return e
		}
		salt, _, _ := strings.Cut(hash, ":")
		if salt == "" {
			salt = "unknown_user_salt"
		}
		if subtle.ConstantTimeCompare([]byte(hash), []byte(password(in.Password, salt))) != 1 {
			return unauthorized
		}
	}
	a, b, f := token(), token(), token()
	reused := false
	e := pgx.BeginFunc(ctx, g.db, func(tx pgx.Tx) error {
		if op != "login" {
			var used bool
			e := tx.QueryRow(ctx, "select user_id,family,used from sessions where refresh=$1 and until_at>now() for update", digest(cookie(r, "refresh"))).Scan(&u.ID, &f, &used)
			if e == pgx.ErrNoRows {
				return unauthorized
			}
			if e != nil {
				return e
			}
			if used || op == "logout" {
				reused = used
				_, e = tx.Exec(ctx, "delete from sessions where family=$1", f)
				return e
			}
			if _, e = tx.Exec(ctx, "update sessions set used=true where refresh=$1", digest(cookie(r, "refresh"))); e != nil {
				return e
			}
		}
		_, e := tx.Exec(ctx, "insert into sessions(access,refresh,family,user_id,expires,until_at) select $1,$2,$3,id,now()+interval '10 minutes',now()+interval '8 hours' from users where id=$4 and active", digest(a), digest(b), f, u.ID)
		return e
	})
	if e != nil {
		return e
	}
	for k, v := range map[string]string{"access": a, "refresh": b} {
		age := 600
		if k == "refresh" {
			age = 28800
		}
		if reused || op == "logout" {
			age = -1
			v = ""
		}
		http.SetCookie(w, &http.Cookie{Name: "nf_" + k, Value: v, Path: "/api/v1", Secure: g.prod || r.TLS != nil, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: age})
	}
	if reused {
		return unauthorized
	}
	reply(w, map[string]string{"status": op})
	return nil
}
func (g *Gateway) authorize(r *http.Request, a *Route) (string, string, error) {
	if a.Public {
		return "", "", nil
	}
	k := r.Header.Get("X-API-Key")
	if k != "" {
		id, _, ok := strings.Cut(k, ".")
		if !ok || len(id) != 24 {
			return "", "", unauthorized
		}
		var hash []byte
		var scopes []string
		e := g.db.QueryRow(r.Context(), "select verifier,scopes from api_keys where id=$1 and revoked is null and expires>now()", id).Scan(&hash, &scopes)
		if e != nil && e != pgx.ErrNoRows {
			return "", "", unavailable
		}
		if subtle.ConstantTimeCompare(hash, digest(k)) != 1 {
			return "", "", unauthorized
		}
		if !slices.Contains(scopes, a.Scope) {
			return "", "", forbidden
		}
		return id, "", nil
	}
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return "", "", unauthorized
	}
	claims := jwt.MapClaims{}
	t, e := jwt.ParseWithClaims(raw, claims, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		pk, ok := g.trust[kid]
		if !ok || t.Header["jku"] != nil || t.Header["jwk"] != nil || t.Header["x5u"] != nil {
			return nil, unauthorized
		}
		return pk, nil
	}, jwt.WithValidMethods([]string{"EdDSA"}), jwt.WithIssuer(g.issuer), jwt.WithAudience(g.audience), jwt.WithExpirationRequired())
	if e != nil || !t.Valid {
		return "", "", unauthorized
	}
	sub, _ := claims.GetSubject()
	exp, _ := claims.GetExpirationTime()
	nbf, _ := claims.GetNotBefore()
	if sub == "" || nbf == nil || exp == nil || exp.Sub(nbf.Time) > 15*time.Minute {
		return "", "", unauthorized
	}
	scope, _ := claims["scope"].(string)
	if !slices.Contains(strings.Fields(scope), a.Scope) {
		return "", "", forbidden
	}
	return "", sub, nil
}
func parseTrust(s string) map[string]ed25519.PublicKey {
	keys := map[string]ed25519.PublicKey{}
	if s != "" {
		for _, p := range strings.Split(s, ",") {
			k, v, _ := strings.Cut(p, ":")
			b, e := base64.StdEncoding.DecodeString(v)
			if e != nil || len(b) != 32 || k == "" {
				panic("invalid public key")
			}
			keys[k] = b
		}
	}
	return keys
}
func (g *Gateway) credentials(w http.ResponseWriter, r *http.Request, u User) error {
	if u.Role != "admin" {
		return forbidden
	}
	ctx := r.Context()
	id := r.PathValue("id")
	users := r.PathValue("type") == "users" || r.URL.Path == "/api/v1/auth/register"
	if r.Method == "GET" {
		n, o := page(r)
		var out = []any{}
		q := "select id,name,scopes,expires,revoked from api_keys where ($1='' or id=$1) order by created desc,id limit $2 offset $3"
		if users {
			q = userSQL + " where ($1='' or u.id=$1) order by u.created desc,u.id limit $2 offset $3"
		}
		rows, e := g.db.Query(ctx, q, id, n, o)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			if users {
				v, e := scanUser(rows)
				if e != nil {
					return e
				}
				out = append(out, v)
			} else {
				var v Key
				if e := rows.Scan(&v.ID, &v.Name, &v.Scopes, &v.Expires, &v.Revoked); e != nil {
					return e
				}
				out = append(out, v)
			}
		}
		if rows.Err() != nil {
			return rows.Err()
		}
		return listing(w, id, out)
	}
	var result any = map[string]string{"status": "removed"}
	action := r.Method + " keys"
	e := pgx.BeginFunc(ctx, g.db, func(tx pgx.Tx) error {
		if _, e := tx.Exec(ctx, "select pg_advisory_xact_lock(793119)"); e != nil {
			return e
		}
		if users {
			action = r.Method + " users"
			var v User
			if r.Method != "DELETE" {
				if e := decode(r, &v); e != nil {
					return e
				}
			}
			if id == "" {
				id = token()[:24]
				v.ID = id
				if e := addUser(ctx, tx, v); e != nil {
					return e
				}
			} else {
				active := r.Method != "DELETE" && (v.Active == nil || *v.Active)
				var name string
				e := tx.QueryRow(ctx, "update users set active=$2 where id=$1 returning name", id, active).Scan(&name)
				if e != nil {
					return e
				}
				if r.Method == "PUT" {
					if !slices.Contains([]string{"admin", "operator", "viewer"}, v.Role) || v.Role == "operator" && !idRE.MatchString(v.Scope) {
						return bad("invalid role or scope")
					}
					if _, e = tx.Exec(ctx, "update user_roles set role=$2,scope=$3 where user_id=$1", id, v.Role, v.Scope); e != nil {
						return e
					}
					if v.Password != "" {
						if len(v.Password) < 12 || len(v.Password) > 256 {
							return bad("invalid password length")
						}
						if _, e = tx.Exec(ctx, "update users set password=$2 where id=$1", id, password(v.Password, token()[:32])); e != nil {
							return e
						}
					}
				}
				if _, e = tx.Exec(ctx, "delete from sessions where user_id=$1", id); e != nil {
					return e
				}
				var ok bool
				if e = tx.QueryRow(ctx, "select exists(select from users u join user_roles r on r.user_id=u.id where active and role='admin')").Scan(&ok); e != nil {
					return e
				}
				if !ok {
					return statusError{409, "last administrator"}
				}
			}
			result = map[string]string{"id": id}
		} else {
			var v Key
			if id != "" {
				e := tx.QueryRow(ctx, "update api_keys set revoked=now() where id=$1 and revoked is null returning name,scopes,expires", id).Scan(&v.Name, &v.Scopes, &v.Expires)
				if e != nil {
					return e
				}
				if r.Method == "POST" {
					action = "rotate " + id
				}
			} else {
				if e := decode(r, &v); e != nil {
					return e
				}
			}
			if r.Method == "POST" {
				if !idRE.MatchString(v.Name) || len(v.Scopes) == 0 || len(v.Scopes) > 32 {
					return bad("name and scopes required")
				}
				for _, s := range v.Scopes {
					if !idRE.MatchString(s) {
						return bad("invalid scope")
					}
				}
				if v.Expires.IsZero() {
					v.Expires = time.Now().Add(30 * 24 * time.Hour)
				}
				if !v.Expires.After(time.Now()) {
					return bad("expiry must be in future")
				}
				id = token()[:24]
				v.ID = id
				v.Secret = id + "." + token()
				v.Revoked = nil
				if _, e := tx.Exec(ctx, "insert into api_keys(id,name,verifier,scopes,expires) values($1,$2,$3,$4,$5)", id, v.Name, digest(v.Secret), v.Scopes, v.Expires); e != nil {
					return e
				}
				result = v
			}
		}
		return audit(ctx, tx, u.ID, action, id, 0, w.Header().Get("X-Request-Id"))
	})
	if e != nil {
		return e
	}
	reply(w, result)
	return nil
}
