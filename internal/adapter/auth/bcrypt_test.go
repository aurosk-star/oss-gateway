package auth

import "testing"

func TestBcryptHasherHashesAndCompares(t *testing.T) {
	hasher := BcryptHasher{}
	hash, err := hasher.Hash("secret")
	if err != nil {
		t.Fatal(err)
	}
	if hash == "secret" || hasher.Compare(hash, "secret") != nil {
		t.Fatal("valid password did not compare")
	}
	if hasher.Compare(hash, "wrong") == nil {
		t.Fatal("wrong password compared successfully")
	}
}
