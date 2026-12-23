package apply

import resiam "github.com/Dynatrace/dtctl/internal/resources/iam"

// UserLabel is how an error names the user with the given id to a person: by
// name, as lookup (an IAM user lookup) finds the user (see resiam.Label), or by
// the id itself when it is not a user id or the lookup fails: the token lacks
// the IAM read scope, or the id is a service user's or one that is gone. It
// makes one call, so it is for an error message, not for a list.
func UserLabel(id string, lookup func(string) (*resiam.User, error)) string {
	if lookup == nil || !IsUUID(id) {
		return id
	}
	user, err := lookup(id)
	if err != nil {
		return id
	}
	return resiam.Label(id, user)
}
