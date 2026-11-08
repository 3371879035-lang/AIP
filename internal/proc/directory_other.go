//go:build !windows

package proc

func PrepareLaunchDirectory(path string) (string, func(), error) {
	return path, func() {}, nil
}
