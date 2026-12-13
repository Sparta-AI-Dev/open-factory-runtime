terraform {
  required_version = ">= 1.6"
  required_providers {
    azurerm = { source = "hashicorp/azurerm", version = "~> 4.0" }
  }
}
variable "name" { type = string }
provider "azurerm" {
  features {}
}
variable "resource_group" { type = string }
variable "region" { type = string }
variable "delegated_subnet_id" { type = string }
variable "private_dns_zone_id" { type = string }
variable "password" {
  type      = string
  sensitive = true
}
resource "azurerm_postgresql_flexible_server" "state" {
  name                          = var.name
  location                      = var.region
  resource_group_name           = var.resource_group
  version                       = "16"
  administrator_login           = "ofradmin"
  administrator_password        = var.password
  sku_name                      = "B_Standard_B1ms"
  storage_mb                    = 32768
  delegated_subnet_id           = var.delegated_subnet_id
  private_dns_zone_id           = var.private_dns_zone_id
  public_network_access_enabled = false
}
resource "azurerm_storage_account" "artifacts" {
  name                            = var.name
  location                        = var.region
  resource_group_name             = var.resource_group
  account_tier                    = "Standard"
  account_replication_type        = "LRS"
  allow_nested_items_to_be_public = false
}
resource "azurerm_storage_container" "artifacts" {
  name                  = "artifacts"
  storage_account_id    = azurerm_storage_account.artifacts.id
  container_access_type = "private"
}
output "host" { value = azurerm_postgresql_flexible_server.state.fqdn }
