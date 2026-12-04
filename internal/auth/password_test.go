package auth

import (
	"strings"
	"testing"
)

// 测试里用最低开销的参数，避免每个用例都吃 19 MiB / 多次迭代。
var fastParams = argonParams{memory: 8, time: 1, threads: 1}

func TestHashAndVerify(t *testing.T) {
	hash, err := HashPassword("correct horse")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Errorf("hash %q does not carry the default params in PHC form", hash)
	}

	tests := []struct {
		name     string
		password string
		want     bool
	}{
		{"right password", "correct horse", true},
		{"wrong password", "correct horsf", false},
		{"empty password", "", false},
		{"prefix of the password", "correct hors", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := VerifyPassword(hash, tt.password)
			if err != nil {
				t.Fatalf("VerifyPassword: %v", err)
			}
			if got != tt.want {
				t.Errorf("VerifyPassword(%q) = %v, want %v", tt.password, got, tt.want)
			}
		})
	}
}

func TestHashUsesFreshSalt(t *testing.T) {
	a, err := hashPassword("same", fastParams)
	if err != nil {
		t.Fatal(err)
	}
	b, err := hashPassword("same", fastParams)
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("two hashes of the same password are identical: salt is not random")
	}
}

// 参数写在哈希里，所以调高默认参数之后旧哈希仍然能验证。
func TestVerifyHonoursParamsInHash(t *testing.T) {
	custom := argonParams{memory: 16, time: 2, threads: 2}
	hash, err := hashPassword("pw", custom)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(hash, "$m=16,t=2,p=2$") {
		t.Fatalf("hash %q does not encode its params", hash)
	}
	if ok, err := VerifyPassword(hash, "pw"); err != nil || !ok {
		t.Fatalf("VerifyPassword with custom params = %v, %v; want true, nil", ok, err)
	}

	// 篡改参数后派生出的密钥不同，必须验证失败而不是报错。
	tampered := strings.Replace(hash, "t=2", "t=3", 1)
	if ok, err := VerifyPassword(tampered, "pw"); err != nil || ok {
		t.Fatalf("VerifyPassword with tampered params = %v, %v; want false, nil", ok, err)
	}
}

func TestVerifyMalformedHash(t *testing.T) {
	valid, err := hashPassword("pw", fastParams)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(valid, "$") // ["", argon2id, v=19, params, salt, key]
	with := func(i int, v string) string {
		p := append([]string(nil), parts...)
		p[i] = v
		return strings.Join(p, "$")
	}

	tests := []struct {
		name    string
		encoded string
	}{
		{"empty", ""},
		{"plain text", "hunter2"},
		{"too few fields", "$argon2id$v=19$m=8,t=1,p=1$c2FsdA"},
		{"too many fields", valid + "$extra"},
		{"other algorithm", with(1, "argon2i")},
		{"unsupported version", with(2, "v=16")},
		{"non numeric version", with(2, "v=x")},
		{"missing param", with(3, "m=8,t=1")},
		{"unknown param", with(3, "m=8,t=1,x=1")},
		{"non numeric param", with(3, "m=8,t=one,p=1")},
		{"zero iterations", with(3, "m=8,t=0,p=1")},
		{"zero threads", with(3, "m=8,t=1,p=0")},
		{"memory below 8*threads", with(3, "m=7,t=1,p=1")},
		{"absurd memory", with(3, "m=4194304,t=1,p=1")},
		{"salt not base64", with(4, "!!!")},
		{"salt too short", with(4, "YQ")},
		{"key not base64", with(5, "!!!")},
		{"key too short", with(5, "YQ")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ok, err := VerifyPassword(tt.encoded, "pw")
			if err == nil || ok {
				t.Fatalf("VerifyPassword(%q) = %v, %v; want false and an error", tt.encoded, ok, err)
			}
		})
	}
}
