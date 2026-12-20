package main

import "testing"

const tarSum = "0000000000000000000000000000000000000000000000000000000000000000  aiagent_1.2.3_linux_amd64.tar.gz\n"
const debSum = "1111111111111111111111111111111111111111111111111111111111111111  aiagent_1.2.3_linux_amd64.deb\n"
const rpmSum = "2222222222222222222222222222222222222222222222222222222222222222  aiagent_1.2.3_linux_amd64.rpm\n"

func TestCheckSumsFileByName(t *testing.T) {
	cases := []struct {
		name string
		in   string
		body string
		ok   bool
	}{
		{"archives list accepts tar.gz", "/tmp/x/SHA256SUMS", tarSum, true},
		{"archives list refuses a package line", "/tmp/x/SHA256SUMS", tarSum + debSum, false},
		{"packages list accepts deb and rpm", "/tmp/x/SHA256SUMS.packages", debSum + rpmSum, true},
		{"packages list refuses a tarball line", "/tmp/x/SHA256SUMS.packages", debSum + tarSum, false},
		{"packages list refuses an empty file", "/tmp/x/SHA256SUMS.packages", "", false},
	}
	for _, c := range cases {
		err := checkSumsFile(c.in, []byte(c.body))
		if (err == nil) != c.ok {
			t.Errorf("%s: err=%v, want ok=%v", c.name, err, c.ok)
		}
	}
}
