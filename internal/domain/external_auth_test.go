package domain

import (
	"reflect"
	"testing"
	"time"
)

func TestExternalAuthDomainContracts(t *testing.T) {
	assertFields(t, reflect.TypeOf(ExternalAuthFlow{}), []string{
		"StateHash", "Provider", "Issuer", "ClientID", "Nonce", "CodeVerifier",
		"CallbackURL", "ServiceURL", "ExpiresAt", "CreatedAt",
	})
	assertFields(t, reflect.TypeOf(ExternalIdentity{}), []string{
		"ID", "UserID", "Provider", "Issuer", "Subject", "IdentityKey", "Disabled",
		"Email", "DisplayName", "LastLoginAt", "CreatedAt", "UpdatedAt",
	})
	assertFields(t, reflect.TypeOf(ExternalIdentityProfile{}), []string{
		"Provider", "Issuer", "Subject", "Username", "Email", "DisplayName",
	})
	if reflect.TypeOf(ExternalAuthFlow{}.ExpiresAt) != reflect.TypeOf(time.Time{}) {
		t.Fatal("ExpiresAt must be time.Time")
	}
}

func TestAuthSettingsExternalFields(t *testing.T) {
	typ := reflect.TypeOf(AuthSettings{})
	for _, name := range []string{
		"OIDCEnable", "OIDCIssuer", "OIDCClientID", "OIDCClientSecretCiphertext", "OIDCRedirectURL",
		"OIDCScopes", "OIDCUsernameClaim", "OIDCDisplayName", "OIDCAutoProvision", "OIDCSuperAdminUsername",
		"CASEnable", "CASServerURL", "CASServiceURL", "CASDisplayName", "CASAutoProvision", "CASSuperAdminUsername",
	} {
		if _, ok := typ.FieldByName(name); !ok {
			t.Errorf("AuthSettings missing field %s", name)
		}
	}
}

func assertFields(t *testing.T, typ reflect.Type, names []string) {
	t.Helper()
	for _, name := range names {
		if _, ok := typ.FieldByName(name); !ok {
			t.Errorf("%s missing field %s", typ.Name(), name)
		}
	}
}
