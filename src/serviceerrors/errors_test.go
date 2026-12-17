package serviceerrors

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWithHintKeepsMessageImmutable(t *testing.T) {
	err := LoginService(CodeSessionStorageUnavailable, "SESSION_STORAGE_UNAVAILABLE", assert.AnError)

	withHint := WithHint(err, "create the table")
	withSameHint := WithHint(withHint, "create the table")

	assert.Equal(t, err.Message, withHint.Message)
	assert.Equal(t, err.Message, withSameHint.Message)
	assert.Equal(t, "create the table", withHint.Hint)
	assert.Equal(t, "Login service error. Please contact support. Error: SESSION_STORAGE_UNAVAILABLE (LS-2004). Admin hint: create the table", MessageWithHint(withHint))
}

func TestPasswordChangeRequiredUsesTheConfiguredMessage(t *testing.T) {
	t.Cleanup(func() { SetPasswordChangeRequiredMessage("") })

	err := PasswordChangeRequired()
	assert.Equal(t, CodePasswordChangeRequired, err.Code)
	assert.Equal(t, "PASSWORD_CHANGE_REQUIRED", err.Name)
	assert.Equal(t, DefaultPasswordChangeRequiredMessage, err.Message)

	SetPasswordChangeRequiredMessage("Change it on the site.")
	assert.Equal(t, "Change it on the site.", PasswordChangeRequired().Message)
}

func TestWithNoticeCopiesTheErrorAndIgnoresEmptyNotices(t *testing.T) {
	original := AuthenticatorRequired()

	noticed := WithNotice(original, "already used")

	assert.Equal(t, "already used", noticed.Notice)
	assert.Equal(t, original.Code, noticed.Code)
	assert.Empty(t, original.Notice, "the shared error value must not be modified")
	assert.Same(t, original, WithNotice(original, ""))
	assert.Nil(t, WithNotice(nil, "already used"))
}
