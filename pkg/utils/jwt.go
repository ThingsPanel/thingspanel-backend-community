package utils

import (
	"errors"
	"time"

	"github.com/golang-jwt/jwt"
	"github.com/sirupsen/logrus"
)

type JWT struct {
	Key interface{}
}

type UserClaims struct {
	Delegated    bool      `json:"delegated,omitempty"`
	ActorID      string    `json:"actor_id,omitempty"`
	ActorVersion int64     `json:"actor_version,omitempty"`
	AuthVersion  int64     `json:"auth_version"`
	ID           string    `json:"id"`
	Email        string    `json:"email"`
	CreateTime   time.Time `json:"create_time"`
	Authority    string    `json:"authority"`
	TenantID     string    `json:"tenant_id"`
	jwt.StandardClaims
}

func NewJWT(key interface{}) *JWT {
	return &JWT{
		Key: key,
	}
}

// 解析token
func (j *JWT) ParseToken(token string) (*UserClaims, error) {
	tokenClaims, err := (&jwt.Parser{ValidMethods: []string{"HS256"}}).ParseWithClaims(token, &UserClaims{AuthVersion: -1}, func(_ *jwt.Token) (interface{}, error) {
		return j.Key, nil
	})
	if err != nil {
		logrus.Error(err.Error())
		return nil, err
	}
	if claims, ok := tokenClaims.Claims.(*UserClaims); ok && tokenClaims.Valid && claims.ID != "" && claims.Id != "" && claims.ExpiresAt > time.Now().Unix() && claims.AuthVersion >= 0 {
		return claims, nil
	}
	return nil, errors.New("invalid token claims")
}
