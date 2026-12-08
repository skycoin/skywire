/**
 * The address of a visor's VPN client page. It is resolved against the
 * document base, so it keeps the desk's /vnet/<port>/ prefix.
 */
export function vpnStatusUrl(key: string): string {
  return new URL('#/vpn/' + key + '/status', document.baseURI).href;
}
