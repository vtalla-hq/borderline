# No AWS account is touched: every AWS call is mocked.
mock_provider "aws" {
  mock_data "aws_iam_policy_document" {
    defaults = { json = "{}" }
  }
  mock_data "aws_ssm_parameter" {
    defaults = { insecure_value = "ami-0123456789abcdef0" }
  }
}

variables {
  budget_alert_email = "owner@example.com"
}

run "server_is_small_and_closed" {
  command = apply # against the mock

  assert {
    condition     = aws_instance.server.instance_type == "t3.small" && aws_instance.server.credit_specification[0].cpu_credits == "standard"
    error_message = "The default server must be small and must not buy extra CPU time."
  }
  assert {
    condition     = aws_instance.server.metadata_options[0].http_tokens == "required" && aws_instance.server.metadata_options[0].http_put_response_hop_limit == 1
    error_message = "Pods must not be able to reach the instance's credentials."
  }
  # Terraform can't show that a rule doesn't exist, so this reads the source as well.
  assert {
    condition     = aws_security_group.server.description == "Outbound only" && !strcontains(file("main.tf"), "ingress") && !strcontains(file("main.tf"), "key_name")
    error_message = "Nothing may be opened to the internet; SSM is the way in."
  }
  assert {
    condition     = aws_instance.server.root_block_device[0].encrypted
    error_message = "The disk must be encrypted."
  }
  assert {
    condition     = strcontains(aws_instance.server.user_data, "version='v1.37.4+k3s1'") && strcontains(aws_instance.server.user_data, "sha256sum -c") && strcontains(aws_instance.server.user_data, "$${version/+/%2B}")
    error_message = "The server must install the pinned, checked k3s version."
  }
}

run "budget_warns_someone" {
  command = plan

  assert {
    condition     = aws_budgets_budget.monthly.limit_amount == "10" && length(aws_budgets_budget.monthly.notification) == 2
    error_message = "The budget needs a limit and two alerts."
  }
  assert {
    condition     = alltrue([for n in aws_budgets_budget.monthly.notification : contains(n.subscriber_email_addresses, "owner@example.com")])
    error_message = "Every alert needs a reader."
  }
}

run "big_servers_are_refused" {
  command = plan
  variables {
    instance_type = "m5.4xlarge"
  }
  expect_failures = [var.instance_type]
}

run "budget_needs_an_email" {
  command = plan
  variables {
    budget_alert_email = "nobody"
  }
  expect_failures = [var.budget_alert_email]
}
