package service

type PasswordHasher interface {
	Hash(string) (string, error)
	Compare(string, string) error
}

type SessionTokenSource interface {
	Generate() (raw string, hash string, err error)
	Hash(raw string) string
}

type PasswordSecretSource interface {
	Generate(length int) (string, error)
}
