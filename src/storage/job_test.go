package storage

import (
	"archive/tar"
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Verify the wire contract independently of the file names used by storage.
func TestJobInputs(t *testing.T) {
	oldPath, oldApps, oldProfiles := appsPath, Apps, Profiles
	t.Cleanup(func() { appsPath, Apps, Profiles = oldPath, oldApps, oldProfiles })
	appsPath, Apps, Profiles = t.TempDir(), newAppResolver(), newProfileResolver()
	for _, account := range []bool{false, true} {
		name := "provisioning"
		if account {
			name = "account"
		}
		t.Run(name, func(t *testing.T) {
			profile := &envProfile{id: name, teamId: "TEST", fixedCert: []byte("p12\x00"), certPass: "pass"}
			Profiles.idToProfileMap[name] = profile
			expected := map[string]string{
				"cert.p12": "p12\x00", "cert_pass.txt": "pass", "team_id.txt": "TEST",
				"args.txt": "-a -d", "user_bundle_id.txt": "org.test.app", "bundle_name.txt": "テスト",
				"tweaks/a.dylib": "first", "tweaks/b.deb": "second",
			}
			if account {
				profile.accountName, profile.accountPass = "user", "secret"
				expected["account_name.txt"], expected["account_pass.txt"] = "user", "secret"
			} else {
				profile.prov = []byte("\x00\xffprov")
				expected["prov.mobileprovision"] = string(profile.prov)
			}
			app, err := Apps.New(strings.NewReader("ipa"), "fixture.ipa", profile, "-a -d", "org.test.app", "Integrated", map[string]io.Reader{
				"a.dylib": strings.NewReader("first"), "b.deb": strings.NewReader("second"),
			})
			require.NoError(t, err)
			require.NoError(t, app.SetString(AppBundleName, "テスト"))
			jobs := newJobResolver()
			jobs.MakeSignJob(app.GetId(), name)
			var buf bytes.Buffer
			require.NoError(t, jobs.TakeLastJob(&buf))
			job, ok := jobs.GetByAppId(app.GetId())
			require.True(t, ok)
			expected["id.txt"] = job.Id
			files := map[string]string{}
			reader := tar.NewReader(&buf)
			for {
				header, err := reader.Next()
				if err == io.EOF {
					break
				}
				require.NoError(t, err)
				if header.Typeflag == tar.TypeDir {
					require.Equal(t, "tweaks", header.Name)
					require.Equal(t, int64(0700), header.Mode)
					continue
				}
				require.Equal(t, int64(0600), header.Mode)
				content, err := io.ReadAll(reader)
				require.NoError(t, err)
				files[header.Name] = string(content)
			}
			require.Equal(t, expected, files)

			dir := t.TempDir()
			_, err = job.PrepareDirectory(dir)
			require.NoError(t, err)
			expected["unsigned.ipa"] = "ipa"
			files = map[string]string{}
			err = fs.WalkDir(os.DirFS(dir), ".", func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				info, err := d.Info()
				if err != nil {
					return err
				}
				require.Zero(t, info.Mode().Perm()&0077)
				content, err := os.ReadFile(filepath.Join(dir, path))
				files[path] = string(content)
				return err
			})
			require.NoError(t, err)
			require.Equal(t, expected, files)
		})
	}
}

func TestOlderJobCleanupKeepsNewCodeChannel(t *testing.T) {
	jobs := newJobResolver()
	claim := func() *ReturnJob {
		jobs.MakeSignJob("app", "profile")
		job, err := jobs.ClaimLastJob()
		require.NoError(t, err)
		return job
	}
	old, current := claim(), claim()
	require.True(t, jobs.DeleteById(old.Id))
	active, ok := jobs.GetByAppId("app")
	require.True(t, ok)
	require.Same(t, current, active)
	require.True(t, active.SubmitCode("012345"))
	require.False(t, active.SubmitCode("654321"))
	require.Equal(t, "012345", <-current.Codes())
}

func TestArchiveFailureClearsJob(t *testing.T) {
	jobs := newJobResolver()
	jobs.MakeSignJob("missing", "profile")
	require.Error(t, jobs.TakeLastJob(io.Discard))
	pending, active := jobs.GetStatusByAppId("missing")
	require.False(t, pending || active)
	require.Empty(t, jobs.idToReturnJobMap)
}
