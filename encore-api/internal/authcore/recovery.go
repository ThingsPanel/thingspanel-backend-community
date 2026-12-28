package authcore

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func (s *Service) Recovery(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	w.Header().Set("Cache-Control", "no-store")
	var in input
	register := false
	switch r.Method {
	case "GET":
		q := r.URL.Query()
		in.Email = q.Get("email")
		register = q.Get("is_register") == "1"
		if !register && q.Get("is_register") != "2" {
			http.Error(w, "invalid purpose", 400)
			return
		}
	case "POST":
		var e error
		in, e = readInput(w, r)
		if e != nil || !validPassword(in.Password) || len(in.VerifyCode) != 6 {
			http.Error(w, "invalid reset", 400)
			return
		}
	default:
		w.WriteHeader(405)
		return
	}
	addr, e := mail.ParseAddress(in.Email)
	if e != nil || addr.Address != in.Email || len(in.Email) > 254 {
		http.Error(w, "invalid email", 400)
		return
	}
	limit := 5
	if r.Method == "GET" {
		limit = 1
	}
	if e = s.Limit(ctx, "verification:"+r.Method+":"+strings.ToLower(in.Email), limit); e != nil {
		reply(w, nil, e)
		return
	}
	u, e := s.Accounts.User(ctx, in.Email, true)
	if e != nil && !errors.Is(e, ErrUnauthorized) {
		reply(w, nil, e)
		return
	}
	if register {
		enabled, err := s.Accounts.Flag(ctx, "enable_reg")
		if err != nil {
			reply(w, nil, err)
			return
		}
		if !enabled || e == nil {
			reply(w, nil, ErrConflict)
			return
		}
	} else if e != nil || u.Email != in.Email || admissible(u) != nil || strings.EqualFold(u.Email, "test@test.cn") {
		reply(w, nil, ErrForbidden)
		return
	}
	key := "auth:reset:" + Digest(u.ID+":"+u.Email+":"+fmt.Sprint(u.Version))
	if register {
		key = "auth:signup:" + Digest(in.Email)
	}
	const consume = `if redis.call('GET',KEYS[1])~=ARGV[1] then return 0 end;redis.call('DEL',KEYS[1]);return 1`
	if r.Method == "GET" {
		send, err := newVerificationSender()
		if err != nil {
			reply(w, nil, ErrUnavailable)
			return
		}
		n, err := rand.Int(rand.Reader, big.NewInt(1000000))
		if err != nil {
			reply(w, nil, ErrUnavailable)
			return
		}
		code := fmt.Sprintf("%06d", n.Int64())
		const ttl = 5 * time.Minute
		if err = s.Redis.Set(ctx, key, code, ttl).Err(); err != nil {
			reply(w, nil, ErrUnavailable)
			return
		}
		if err = send(ctx, in.Email, code, register, time.Now().Add(ttl)); err != nil {
			s.Redis.Eval(ctx, consume, []string{key}, code)
			reply(w, nil, ErrUnavailable)
			return
		}
		reply(w, nil, nil)
		return
	}
	a, ok := s.Accounts.(*SQLAccounts)
	if !ok {
		reply(w, nil, ErrUnavailable)
		return
	}
	n, err := s.Redis.Eval(ctx, consume, []string{key}, in.VerifyCode).Int()
	if err != nil {
		reply(w, nil, ErrUnavailable)
		return
	}
	if n != 1 {
		reply(w, nil, ErrUnauthorized)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	if err != nil {
		reply(w, nil, ErrUnavailable)
		return
	}
	reply(w, nil, a.replacePassword(ctx, u, string(hash)))
}
