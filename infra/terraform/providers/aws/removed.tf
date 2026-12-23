# Decouple secret/operator SSM param VALUES from Terraform (#249, ADR-0110).
#
# These params used to be `var`-driven `aws_ssm_parameter` resources. A lost or
# partial local var file collapsed their `count` to 0, so a plan proposed to
# DELETE the live SSM secrets — a missing tfvars made `apply` destructive. They
# are now written out-of-band with `aws ssm put-parameter` (gen-secrets.sh /
# secrets.auto.tfvars.example); Terraform owns the KMS key + IAM, never the values.
#
# `removed` blocks (OpenTofu >= 1.7) drop each address from STATE without touching
# the SSM value (`lifecycle { destroy = false }`). For a resource that was never
# created (count-gated, value never supplied) the block is a harmless no-op. After
# the migration apply has been run on every checkout's state, these blocks can be
# deleted. Fallback for tofu < 1.7: `tofu state rm <address>` per address.
#
# `from` references the resource WITHOUT an index; OpenTofu removes every instance
# (including the [0] of the count-gated ones).

removed {
  from = aws_ssm_parameter.collective_root_key
  lifecycle { destroy = false }
}

removed {
  from = aws_ssm_parameter.collective_root_key_new
  lifecycle { destroy = false }
}

removed {
  from = aws_ssm_parameter.collective_signing_key_pem
  lifecycle { destroy = false }
}

removed {
  from = aws_ssm_parameter.postgres_password
  lifecycle { destroy = false }
}

removed {
  from = aws_ssm_parameter.keycloak_admin_password
  lifecycle { destroy = false }
}

removed {
  from = aws_ssm_parameter.anthropic_api_key
  lifecycle { destroy = false }
}

removed {
  from = aws_ssm_parameter.demo_kai_password
  lifecycle { destroy = false }
}

removed {
  from = aws_ssm_parameter.demo_noor_password
  lifecycle { destroy = false }
}

removed {
  from = aws_ssm_parameter.demo_sam_password
  lifecycle { destroy = false }
}

removed {
  from = aws_ssm_parameter.demo_priya_password
  lifecycle { destroy = false }
}

removed {
  from = aws_ssm_parameter.demo_marcus_password
  lifecycle { destroy = false }
}

removed {
  from = aws_ssm_parameter.demo_jo_password
  lifecycle { destroy = false }
}

removed {
  from = aws_ssm_parameter.github_deploy_token
  lifecycle { destroy = false }
}

# Operator/release-owned: the release process sets DESIRED_VERSION via
# put-parameter (collective-release skill). It was NOT count-gated, so it was
# always in state and every apply reset it to a stale var.desired_version,
# silently undoing a release — this block ends that fight.
removed {
  from = aws_ssm_parameter.desired_version
  lifecycle { destroy = false }
}
