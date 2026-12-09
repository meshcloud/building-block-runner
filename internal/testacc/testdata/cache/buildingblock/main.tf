terraform {
  required_providers {
    null = {
      source = "hashicorp/null"
    }
  }
}

resource "null_resource" "this" {}

output "text" {
  value = null_resource.this.id
}
