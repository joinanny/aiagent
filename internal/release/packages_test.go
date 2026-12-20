package release

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestExtraPackageFilesDoNotBreakTarballVerify(t *testing.T) {
	pub, priv := keypair(t)
	dir := releaseDir(t, priv, "0.36.0", goodArchive(t))
	write(t, filepath.Join(dir, "aiagent_0.36.0_linux_amd64.deb"), []byte("deb"))
	write(t, filepath.Join(dir, "aiagent_0.36.0_linux_amd64.rpm"), []byte("rpm"))
	write(t, filepath.Join(dir, PackageSumsFile), []byte("x"))
	write(t, filepath.Join(dir, PackageSigFile), []byte("x"))
	if _, err := Verify(dir, "linux", "amd64", pub); err != nil {
		t.Fatalf("extra package files broke Verify: %v", err)
	}
}

func packagedRelease(t *testing.T, ver string) (string, []byte, []byte) {
	t.Helper()
	pub, priv := keypair(t)
	dir := t.TempDir()
	deb, rpm := []byte("deb bytes"), []byte("rpm bytes")
	dn, rn := "aiagent_"+ver+"_linux_amd64.deb", "aiagent_"+ver+"_linux_amd64.rpm"
	write(t, filepath.Join(dir, dn), deb)
	write(t, filepath.Join(dir, rn), rpm)
	sums := []byte(sumLine(dn, deb) + sumLine(rn, rpm))
	write(t, filepath.Join(dir, PackageSumsFile), sums)
	write(t, filepath.Join(dir, PackageSigFile), sign(priv, sums))
	return dir, pub, nil
}

func TestVerifyPackages(t *testing.T) {
	dir, pub, _ := packagedRelease(t, "0.36.0")
	got, err := VerifyPackages(dir, pub)
	if err != nil || len(got) != 2 {
		t.Fatalf("VerifyPackages = %v, %v", got, err)
	}
}

func TestVerifyPackagesAbsentIsNotAnError(t *testing.T) {
	pub, _ := keypair(t)
	got, err := VerifyPackages(t.TempDir(), pub)
	if err != nil || len(got) != 0 {
		t.Fatalf("no package list: %v, %v", got, err)
	}
}

func TestVerifyPackagesRefuses(t *testing.T) {
	other, _ := keypair(t)
	cases := map[string]func(dir string) []byte{
		"wrong key": func(string) []byte { return other },
		"tampered package": func(dir string) []byte {
			write(t, filepath.Join(dir, "aiagent_0.36.0_linux_amd64.deb"), []byte("evil"))
			return nil
		},
		"unlisted package": func(dir string) []byte {
			write(t, filepath.Join(dir, "aiagent_0.36.0_linux_arm64.deb"), []byte("sneaky"))
			return nil
		},
		"no signature": func(dir string) []byte {
			write(t, filepath.Join(dir, PackageSigFile), []byte(""))
			return nil
		},
		"tarball line in the package list": func(dir string) []byte {
			sums := sumLine("aiagent_0.36.0_linux_amd64.tar.gz", []byte("x"))
			write(t, filepath.Join(dir, PackageSumsFile), []byte(sums))
			return nil
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			dir, pub, _ := packagedRelease(t, "0.36.0")
			if k := mutate(dir); k != nil {
				pub = k
			}
			if _, err := VerifyPackages(dir, pub); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

func TestParsePackageSums(t *testing.T) {
	h := strings.Repeat("a", 64)
	for _, bad := range []string{
		"", h + "  aiagent_1.0.0_linux_amd64.exe\n",
		h + "  aiagent_1.0.0_linux_amd64.deb\n" + h + "  aiagent_1.0.0_linux_amd64.deb\n",
		h + "  aiagent_1.0.0_linux_amd64.deb\n" + h + "  aiagent_1.0.1_linux_amd64.rpm\n",
		h + "  ../aiagent_1.0.0_linux_amd64.deb\n",
	} {
		if _, err := ParsePackageSums([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	m, err := ParsePackageSums([]byte(h + "  aiagent_1.0.0_linux_arm64.rpm\n"))
	if err != nil || len(m) != 1 {
		t.Fatalf("%v %v", m, err)
	}
}
