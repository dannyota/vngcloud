package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/storage"
)

const serviceAccountIDFlagName = "service-account-id"

func registerCreateS3KeyFlags(cmd *cobra.Command) {
	registerSecretFileFlag(cmd)
	cmd.Flags().String(serviceAccountIDFlagName, "",
		"IAM service account ID to restrict the key to; the key is attached before its secret is written")
}

func guardCreateS3Key(cmd *cobra.Command, in any) error {
	if err := guardSecretFilePath(cmd, in); err != nil {
		return err
	}
	if !cmd.Flags().Changed(serviceAccountIDFlagName) {
		return nil
	}
	id, _ := cmd.Flags().GetString(serviceAccountIDFlagName)
	if err := core.CheckPathID("create-s3-key", "--"+serviceAccountIDFlagName, id); err != nil {
		return newUsageError("%s", err)
	}
	return nil
}

// attachFailedError reports an attach that failed inside create-s3-key. It
// wraps the attach's own error, so the envelope keeps the attach's code, and
// it always exits 1.
type attachFailedError struct {
	msg string
	err error
}

func (e attachFailedError) Error() string { return e.msg }

func (e attachFailedError) Unwrap() error { return e.err }

// attachNewS3Key restricts a key this command just created. On any failure,
// an ambiguous 5xx included, it deletes the key, so a secret for an
// unrestricted key never exists. If that delete fails, the error names the
// key so a person can delete it.
func attachNewS3Key(client *storage.Client, ctx context.Context, in *storage.CreateS3KeyInput, keyID, serviceAccountID string) error {
	_, err := client.AttachS3Key(ctx, &storage.AttachS3KeyInput{
		Region: in.Region, ProjectID: in.ProjectID, UserKeyID: keyID, ServiceAccountID: serviceAccountID,
	})
	if err == nil {
		return nil
	}
	if delErr := deleteUnusableS3Key(client, ctx, in, keyID); delErr != nil {
		return attachFailedError{err: err, msg: fmt.Sprintf(
			"s3 key %s exists, unrestricted, and could not be deleted; delete it manually; the attach failed: %s",
			keyID, err)}
	}
	return attachFailedError{err: err, msg: fmt.Sprintf(
		"s3 key %s was created but could not be attached: %s; the key was deleted and no file was written", keyID, err)}
}
