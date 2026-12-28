terraform {
  required_version = ">= 1.11"
  required_providers {
    garage = {
      source = "vhco-pro/garage"
    }
    vault = {
      source = "hashicorp/vault"
    }
  }
}

ephemeral "vault_kv_secret_v2" "garage_key" {
  mount = "secret"
  name  = "garage/app"
}

resource "garage_key_write_only" "app" {
  access_key_id_wo     = ephemeral.vault_kv_secret_v2.garage_key.data["access_key_id"]
  secret_access_key_wo = ephemeral.vault_kv_secret_v2.garage_key.data["secret_access_key"]
}
