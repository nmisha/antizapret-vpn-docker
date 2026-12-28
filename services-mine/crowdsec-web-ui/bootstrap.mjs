// The pinned image runs this command as node via its original entrypoint.
import { Server } from 'node:http';

const env = process.env;
const mode = env.CROWDSEC_UI_AUTH_MODE;
const sso = mode === 'oidc' || mode === 'hybrid';
const enabled = mode !== 'disabled';
const fail = message => {
  console.error('CrowdSec UI:', message);
  process.exit(1);
};
if (!['disabled', 'local', 'oidc', 'hybrid'].includes(mode)) fail('Invalid CROWDSEC_UI_AUTH_MODE');

const group = value => value?.trim() ? [value.trim()] : [];
const oidc = {};
if (sso) {
  const issuer = env.CROWDSEC_UI_OIDC_ISSUER;
  const secret = env.CROWDSEC_UI_OIDC_CLIENT_SECRET;
  const auto = env.CROWDSEC_UI_OIDC_AUTO_LOGIN ?? 'true';
  const url = URL.canParse(issuer) && new URL(issuer);
  if (!url || url.protocol !== 'https:' || url.username || url.password || url.search || url.hash ||
      !env.CROWDSEC_UI_OIDC_CLIENT_ID?.trim() || !secret?.trim() || secret === 'OIDC_SECRET' ||
      !env.CROWDSEC_UI_OIDC_ADMIN_GROUP?.trim() || !['true', 'false'].includes(auto)) {
    fail('Check HTTPS issuer, client ID, secret, admin group and auto-login');
  }
  const groups = [env.CROWDSEC_UI_OIDC_ADMIN_GROUP, env.CROWDSEC_UI_OIDC_OPERATOR_GROUP,
    env.CROWDSEC_UI_OIDC_VIEWER_GROUP].flatMap(group);
  if (groups.some(name => name.includes(',')) || new Set(groups).size !== groups.length) {
    fail('Use a distinct single group for each OIDC role');
  }
  Object.assign(oidc, {
    issuerUrl: issuer, clientId: env.CROWDSEC_UI_OIDC_CLIENT_ID,
    clientSecret: { env: 'CROWDSEC_UI_OIDC_CLIENT_SECRET' },
    scope: 'openid profile email groups', groupsClaim: 'groups',
    adminGroups: group(env.CROWDSEC_UI_OIDC_ADMIN_GROUP),
    operatorGroups: group(env.CROWDSEC_UI_OIDC_OPERATOR_GROUP),
    readOnlyGroups: group(env.CROWDSEC_UI_OIDC_VIEWER_GROUP),
    unmatchedRole: 'deny', autoLogin: mode === 'oidc' && auto === 'true',
    autoLinkUsername: false,
  });
}
// Replace the whole managed section so a first-run issuer cannot survive a switch to local.
env.CONFIG_AUTH = JSON.stringify({ enabled, passwordLogin: { enabled: mode !== 'oidc' }, oidc });
const username = env.CROWDSEC_UI_ADMIN_USERNAME?.trim();
const password = env.CROWDSEC_UI_ADMIN_PASSWORD;
delete env.CROWDSEC_UI_ADMIN_PASSWORD;

// The image bundles the controller and HTTP startup in one ES module.
// Hold the listener until the in-process setup request finishes, avoiding a
// race with another client on either overlay. Recheck this on image updates.
const listen = Server.prototype.listen;
let pending;
Server.prototype.listen = function (...args) {
  if (pending) fail('Unexpected second HTTP listener');
  pending = { server: this, args };
  return this;
};
const { controller, server } = await import('/app/dist/server/index.js');
Server.prototype.listen = listen;
if (pending?.server !== server) fail('Unsupported HTTP startup');
const request = (path, options) => controller.fetch(new Request('http://localhost/api/auth/' + path, options));
const status = await (await request('status')).json();
if (status.authEnabled !== enabled || status.oidcEnabled !== sso ||
    status.passwordLoginDisabled !== (mode === 'oidc')) fail('Unexpected authentication settings');
if (status.setupRequired) {
  if (!username || !password || password === 'ADMIN_PASSWORD') fail('Set initial administrator credentials');
  const response = await request('setup', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ username, password }),
  });
  if (!response.ok) fail('Administrator setup rejected. Check username and password policy.');
}
if (mode === 'local' || mode === 'hybrid') {
  const hasAdmin = controller.database.listAuthUsers().some(
    user => user.role === 'admin' && !user.disabled && user.password_hash);
  if (!hasAdmin && mode === 'local') fail('Create a local administrator in hybrid mode first');
  if (!hasAdmin) console.warn('No local administrator. Use OIDC to create one.');
}
console.log('CrowdSec UI authentication mode:', mode);
listen.apply(server, pending.args);
