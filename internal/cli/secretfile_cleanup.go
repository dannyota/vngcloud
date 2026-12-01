package cli

import (
	"errors"
	"net/http"

	"danny.vn/vngcloud"
)

func sshKeyCleanupDone(err error) bool {
	if err == nil {
		return true
	}
	var api *vngcloud.APIError
	return vngcloud.IsNotFound(err) && errors.As(err, &api) && api.StatusCode == http.StatusBadRequest
}

func serviceAccountCleanupDone(err error) bool {
	return err == nil
}

func s3KeyCleanupDone(err error) bool {
	return err == nil || isKeyAlreadyDeleted(err)
}
