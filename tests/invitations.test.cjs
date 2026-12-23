const test = require('node:test');
const assert = require('node:assert/strict');
const {readFileSync} = require('node:fs');
const {join} = require('node:path');

const section = (page, start, end) => page.slice(page.indexOf(start), page.indexOf(end, page.indexOf(start)));
const index = readFileSync(join(__dirname, '../web/index.html'), 'utf8');
const admin = readFileSync(join(__dirname, '../web/admin.html'), 'utf8');
const location = {origin: 'https://example.org'};
const roles = {master: 'Мастер'};
const main = Function('CFG', 'location', 'ROLE', 'orgName',
  section(index, 'function inviteTelegramLink(', 'function inviteCodeSheet(') + 'return invitationText;');
const panel = Function('state', 'location', 'roles',
  section(admin, 'function inviteTelegramLink(', 'function inviteActions(') + 'return invitationText;');
const normalize = Function(section(index, 'function normalizeInviteCode(', 'function startInviteCode(') + 'return normalizeInviteCode;')();
const code = 'ABCDEFGH23';

test('Оба приглашения ставят Telegram первым, ручной код в обратных кавычках, вход с ПК последним', () => {
  const expected = 'Приглашение в лесопилку «Тест»\nРоль: Мастер\n\n' +
    'Открыть в Telegram (вход в 1 нажатие):\nhttps://t.me/Test_bot?startapp=inv_ABCDEFGH23\n\n' +
    'Код для входа вручную (нажмите на код, чтобы скопировать):\n`ABCDEFGH23`\n\n' +
    'Вход с компьютера: https://example.org';
  const cfg = {bot_username: ''}, state = {botUsername: ''};
  const indexText = main(cfg, location, roles, () => 'Тест');
  const adminText = panel(state, location, roles);
  const fallback = expected.replace('Открыть в Telegram (вход в 1 нажатие):\nhttps://t.me/Test_bot?startapp=inv_ABCDEFGH23\n\n', '');
  assert.equal(indexText(code, 'master'), fallback);
  assert.equal(adminText(code, 'master', 'Тест'), fallback);
  cfg.bot_username = state.botUsername = 'Test_bot';
  assert.equal(indexText(code, 'master'), expected);
  assert.equal(adminText(code, 'master', 'Тест'), expected);
});

test('Код можно вставить с пробелами, кавычками и префиксом inv_', () => {
  for (const raw of [code, '  `abcdefgh23`  ', '«abc defgh23»', '“ inv_ABCDEFGH23 ”', " 'ABCDEFGH23' ", '\t\nABCDEFGH23\u00a0']) {
    assert.equal(normalize(raw), code);
  }
});
