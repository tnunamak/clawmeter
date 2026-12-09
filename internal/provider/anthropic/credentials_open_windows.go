package anthropic

import "os"

func openCredentialsFile(path string) (*os.File, error) {
	return os.Open(path)
}
