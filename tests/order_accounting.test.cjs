const test = require('node:test');
const assert = require('node:assert/strict');
const {readFileSync} = require('node:fs');
const {join} = require('node:path');

const page = readFileSync(join(__dirname, '../web/index.html'), 'utf8');
const section = (start, end) => page.slice(page.indexOf(start), page.indexOf(end, page.indexOf(start)));
const calculate = Function('D', 'boardLabel', 'hasInvalidPDFText', 'FW_NAMES',
  section('const isUnedged =', 'const boardTitle =') +
  section('const boardGroupKey =', 'const logGroupKey =') +
  section('const osum =', 'const payTxt =') +
  section('const positiveInt =', 'const rounded =') +
  'const lenM = mm => mm/1000 + " м";' +
  section('const poleSpec =', 'function timberLines(') +
  section('function poleData(', 'function selectPoleLog(') +
  section('function takeBoardLitres(', 'const orderSummary =') +
  section('function mergeCart(', 'function readCart(') +
  'return {orderDraft, cents, oDue, boardGroupKey, groupBoards, mergeCart};');

const board = {id: 5, count: 2, volume_m3: 0.017};
const row = {type: 'board', board: 5, cnt: 1, price: 12345};
const draft = {delivery: 0.01, extra: 0.02, rows: [row, row, {type: 'firewood', kind: 'split', vol: 0.009, price: 12345}]};
function editor(b = board) {
  return calculate({boards: [b], con: {}, fw: {split_m3: 1}}, () => 'Доска', () => false, {split: 'Колотые'});
}

test('Заказ совпадает с TestOrderAccounting в PostgreSQL, повторный расчёт не меняет склад', () => {
  const {orderDraft, oDue} = editor();
  for (let i = 0; i < 2; i++) {
    const result = orderDraft(draft);
    assert.equal(result.error, '');
    assert.equal(result.volume, 0.026);
    assert.equal(result.total, 321.01);
    assert.equal(oDue({total_price: result.total, paid_amount: 321}), 0.01);
  }
});

test('При разных ценах вторая строка получает 8 литров из 17', () => {
  const {orderDraft} = editor();
  const result = orderDraft({...draft, rows: [row, {...row, price: 1000}]});
  assert.equal(result.total, 119.14);
  assert.equal(result.volume, 0.017);
});

test('Нельзя оставить штуки без объёма или внести доли копейки', () => {
  const {orderDraft, cents} = editor({...board, volume_m3: 0.001});
  assert.ok(orderDraft({...draft, rows: [row]}).error);
  assert.ok(orderDraft({...draft, rows: [{...row, cnt: 2, price: 1.005}]}).error);
  assert.ok(Number.isNaN(cents('0,001')));
  assert.equal(cents('111,11'), 11111);
});

const edged = {board_type:'edged', species:'Ель', grade:'1', height_mm:25, width_mm:100, length_mm:3400};
const unedged = {...edged, board_type:'unedged', width_mm:0};
function catalogDraft(batches, items) {
  const {orderDraft, boardGroupKey, groupBoards, mergeCart} = editor();
  const rows = items.map(([spec,cnt,price]) => ({type:'board', spec, board:boardGroupKey(spec), cnt, price}));
  return orderDraft({rows:mergeCart(rows), groups:groupBoards(batches), delivery:0, extra:0});
}

test('Обрезная доска из 102 партий совпадает с TestCatalogPieceSawingFIFO', () => {
  const batches = Array.from({length:101}, (_,id) => ({...edged,id:id+1,count:1,volume_m3:.009}));
  batches.unshift({...edged,id:102,count:9,volume_m3:.077});
  const d = catalogDraft(batches, [[edged,101,1000.09], [edged,3,1000.09]]);
  assert.equal(d.error, '');
  assert.equal(d.lines.size, 1);
  assert.equal(d.count, 104);
  assert.equal(d.volume, .884);
  assert.equal(d.total, 884.08);
  assert.equal(d.stock[0].used, 935);
  assert.equal(batches[0].count, 9);
});

test('Необрезная списывается по id вне зависимости от порядка загрузки и цены', () => {
  const batches = [{...unedged,id:3,count:6,volume_m3:.21}, {...unedged,id:1,grade:'2',count:50,volume_m3:2},
    {...unedged,id:2,count:2,volume_m3:.051}];
  const d = catalogDraft(batches, [[unedged,1,1000], [unedged,3,2000]]);
  assert.equal(d.error, '');
  assert.deepEqual([...d.lines.values()].map(l => l.litres), [26,95]);
  assert.equal(d.total, 216);
  assert.equal(d.volume, .121);
});

test('Нехватка считается суммарно по сортам с учётом уже добавленных строк', () => {
  const second = {...edged,grade:'2'};
  const batches = [{...edged,id:1,count:4,volume_m3:.034}, {...second,id:2,count:6,volume_m3:.051}];
  const d = catalogDraft(batches, [[edged,3,1000], [second,7,1500], [edged,3,2000]]);
  assert.equal(d.error, '');
  assert.deepEqual(d.stock.map(s => [s.short,s.amount-s.available]), [[true,2],[true,1]]);
  assert.equal(d.volume, .112);
  assert.equal(d.total, 168);
});

test('Заказ без строк и необрезная до замера не требуют наличия', () => {
  for (const rows of [[], [[unedged,3,1000]]]) {
    const d = catalogDraft([], rows);
    assert.equal(d.error, '');
    assert.equal(d.volume, 0);
    assert.equal(d.total, 0);
  }
  const d = catalogDraft([{...unedged,id:1,count:2,volume_m3:.051}], [[unedged,5,1000]]);
  assert.equal(d.error, '');
  assert.equal(d.total, 51);
  assert.equal(d.volume, .051);
  assert.equal(d.count, 5);
  assert.equal(d.stock[0].short, true);
});

test('Нельзя провести две отдельные партии по пол-литра с нулевой долей во второй', () => {
  const small = {...edged,height_mm:10,width_mm:50,length_mm:1000};
  const batches = [1,2].map(id => ({...small,id,count:1,volume_m3:.001}));
  assert.ok(catalogDraft(batches, [[small,2,1000]]).invalid);
});

test('Брёвна считаются по литрам, столбы по штукам даже без наличия', () => {
  const log = {id: 7, count: 3, volume_m3: 1, species:'Сосна', length_mm:6000, diameter_mm:240};
  const whole = {type:'whole', log_id:7, cnt:1, price:100.50};
  const pole = {type:'pole', species:'Сосна', len:2500, dia:0, cnt:3, price:100.01};
  const {orderDraft} = calculate({logs:[log], poles:[], boards:[board], con:{}, fw:{split_m3:1}},
    () => 'Доска', () => false, {split:'Колотые'});
  const result = orderDraft({...draft,rows:[...draft.rows,whole,pole]});
  assert.equal(result.error, '');
  assert.equal(result.volume, 0.359);
  assert.equal(result.total, 654.51);
  assert.equal(result.stock.find(s => s.pole).short, true);
  assert.ok(orderDraft({...draft,rows:[whole,whole]}).error);
  assert.ok(orderDraft({...draft,rows:[{...whole,cnt:4}]}).error);
  assert.ok(orderDraft({...draft,rows:[{...pole,cnt:1.5}]}).error);
  assert.equal(log.count,3);
});

test('При подборе столбов вычитается вся комплектация других строк', () => {
  const current = {id:1,count:5,packed_count:2,ready_count:2};
  const other = {id:2,count:4,packed_count:4,ready_count:1};
  const form = {packing:{type:'pole',order:{pole_items:[current,other]},poles:new Map([['key',{count:5}]])}};
  const fields = Function('$','poleKey','sum','esc','poleLabel','countText','moneyText','packingPreview',
    section('function packExtraFields(', 'function packExtraPreview(')+'return packExtraFields;');
  const str = String;
  fields(()=>({value:'1'}),()=>'key',(rows,key)=>rows.reduce((n,r)=>n+r[key],0),str,str,str,str,()=>{})(form);
  assert.equal(form.packing.available,1);
});

test('Завершение передаёт версию показанного заказа и обновляет список при конфликте', async () => {
  const version = '2026-12-26T12:34:56.123456Z', messages = [];
  let request;
  const complete = Function('api','notify','toast','show','S','staleRequest',
    section('async function doComplete(', 'function pdfSheet(')+'return doComplete;')(
    async (url,opts)=>{request=[url,opts.method,JSON.parse(opts.body)]; throw {status:409,message:'Заказ изменён'};},
    ()=>{},message=>messages.push(message),view=>messages.push(view),{cur:'orders'},{});
  await complete(7,{dataset:{updatedAt:version},classList:{add(){}}});
  assert.deepEqual(request,['/orders/7/complete','PUT',{expected_updated_at:version}]);
  assert.deepEqual(messages,['Заказ изменён','orders']);
});

test('Прямая продажа отправляет подтверждённую сумму с доплатами', async () => {
  const form = {cart:{},isConnected:true,value:'А123'};
  let request;
  const sell = Function('$','orgEpoch','vals','orderDraft','canOrd','hasInvalidPDFText','FORMS','ask','D',
    'moneyText','FK','api','notify','toast','S','go',
    section('function canSellNow(', 'function orderPreview(')+'return sellNow;')(
    ()=>form,1,()=>({con:1,rows:[{type:'board'}]}),()=>({total:120.01,stock:[]}),()=>true,()=>false,
    {order:{body:()=>({delivery_price:20})}},async()=>true,{con:{1:'Клиент'}},String,'order',
    async (_,opts)=>{request=JSON.parse(opts.body);},()=>{},()=>{},{},()=>{});
  await sell(null,{});
  assert.equal(request.expected_total,120.01);
});
