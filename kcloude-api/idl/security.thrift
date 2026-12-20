namespace go security

include "common.thrift"

struct LoginRequest {
  1: string username
  2: string password
  3: string otp
}

struct LoginResponse {
  1: i64 code
  2: string message
  3: string token
  4: common.UserInfo user
}

struct VerifyRequest {
  1: string token
}

struct VerifyResponse {
  1: i64 code
  2: string message
  3: common.UserInfo user
}

struct AuditEvent {
  1: string actor
  2: string action
  3: string resource
  4: string detail
  5: string ip
  6: string cluster
  7: string result
}

struct CommonResponse {
  1: i64 code
  2: string message
}

service SecurityService {
  LoginResponse Login(1: LoginRequest req)
  VerifyResponse VerifyToken(1: VerifyRequest req)
  CommonResponse WriteAudit(1: AuditEvent event)
}
