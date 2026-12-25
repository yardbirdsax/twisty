#!/usr/bin/env bash
# Template test: the web identity volume and env vars render only when
# routes.webIdentity.roleArn is set, and static keys are used otherwise.
set -euo pipefail
cd "$(dirname "$0")"

render() {
  helm template t twisty -f ci/values.yaml --set routes.bucket=b --set routes.table=t "$@"
}

static="$(render)"
grep -q AWS_ACCESS_KEY_ID <<<"$static"
! grep -q -e AWS_ROLE_ARN -e AWS_WEB_IDENTITY_TOKEN_FILE -e serviceAccountToken <<<"$static"

none="$(helm template t twisty -f ci/values.yaml --set routes.webIdentity.roleArn=arn:aws:iam::111111111111:role/example)"
! grep -q -e AWS_ROLE_ARN -e serviceAccountToken <<<"$none"

wi="$(render --set routes.webIdentity.roleArn=arn:aws:iam::111111111111:role/example --set serviceAccountName=example)"
grep -q 'AWS_ROLE_ARN' <<<"$wi"
grep -q 'value: /var/run/secrets/aws/aws-token' <<<"$wi"
grep -q 'audience: sts.amazonaws.com' <<<"$wi"
grep -q 'expirationSeconds: 3600' <<<"$wi"
grep -q 'serviceAccountName: example' <<<"$wi"
! grep -q -e AWS_ACCESS_KEY_ID -e AWS_SECRET_ACCESS_KEY <<<"$wi"
echo ok
