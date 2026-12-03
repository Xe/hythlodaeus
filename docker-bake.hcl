variable "ALPINE_VERSION" { default = "edge" }
variable "GO_VERSION" { default = "1.27" }
variable "GITHUB_SHA" { default = "devel" }

group "default" {
  targets = [
    "hythlodaeus",
  ]
}

target "hythlodaeus" {
  args = {
    ALPINE_VERSION = null
    GO_VERSION = null
    COMPONENT = "hythlodaeus"
  }
  context = "."
  dockerfile = "./docker/alpine.Dockerfile"
  platforms = [
    "linux/amd64",
    "linux/arm64",
  ]
  pull = true
  tags = [
    "git.xeserv.us/techaro/hythlodaeus:${GITHUB_SHA}"
  ]
}