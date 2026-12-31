namespace go common

struct UserInfo {
  1: string username
  2: string name
  3: string email
  4: list<string> roles
  5: string clusters
  6: bool mfa
  7: string status
}
