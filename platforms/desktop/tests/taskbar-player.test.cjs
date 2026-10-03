const test=require('node:test'),assert=require('node:assert/strict'),{EventEmitter}=require('node:events');
const {TaskbarPlayer}=require('../taskbar-player.cjs');
function fixture(){
  const window=new EventEmitter();window.webContents=new EventEmitter();window.events=[];window.destroyed=false;window.hooks=new Map();
  Object.assign(window,{isDestroyed:()=>window.destroyed,getNativeWindowHandle:()=>Buffer.alloc(8),
    setThumbarButtons:buttons=>{window.buttons=buttons;return true;},setThumbnailToolTip:title=>{window.tooltip=title;},
    hookWindowMessage:(id,callback)=>window.hooks.set(id,callback)});
  window.webContents.send=(...values)=>window.events.push(values);
  const calls=[];const adapter={configure:(...args)=>{calls.push(['configure',...args]);return 0;},invalidate:()=>{calls.push(['invalidate']);return 0;},bitmap:(...args)=>{calls.push(['bitmap',...args]);return 0;}};
  const player=new TaskbarPlayer(window,{createFromPath:p=>p},{platform:'win32',adapter});return{window,calls,player};
}
test('thumbnail controls dispatch existing transport commands and disable on busy/reset',()=>{
  const {window,player}=fixture();
  assert(window.buttons.every(b=>b.flags.includes('disabled')));
  player.update({title:'Track',artist:'Artist',key:'one',playing:true,enabled:true});
  assert.equal(window.tooltip,'Track — Artist');assert.equal(window.buttons[1].tooltip,'일시정지');
  for(const button of window.buttons)button.click();
  assert.deepEqual(window.events.map(e=>e[1]),['previous','pause','next','stop']);
  player.update({title:'Track',key:'one',enabled:false});window.events=[];
  for(const button of window.buttons)button.click();assert.equal(window.events.length,0);
  player.reset();assert(window.buttons.every(b=>b.flags.includes('disabled')));assert.equal(window.tooltip,'Music Core');player.dispose();
});
test('DWM dimensions are bounded; late images from a prior track and malformed buffers are refused',()=>{
  const {window,calls,player}=fixture();player.update({title:'one',key:'one',enabled:true});
  const message=Buffer.alloc(8);message.writeUInt32LE((240<<16)|100);
  window.hooks.get(0x323)(Buffer.alloc(8),message);
  const request=window.events.at(-1)[1];assert(request.width<=240&&request.height<=100);
  assert.equal(player.respond(request.id,new Uint8Array(1)),false);
  assert.equal(player.respond(request.id,new Uint8Array(request.width*request.height*4)),true);
  player.update({title:'two',key:'two',enabled:true});
  assert.equal(player.respond(request.id,new Uint8Array(request.width*request.height*4)),false);
  player.reset();assert.equal(player.respond(request.id,new Uint8Array(request.width*request.height*4)),false);
  assert.equal(calls.filter(v=>v[0]==='bitmap').length,1);player.dispose();
});
test('no request timer while idle; pause cancels a hover update',()=>{
  const {player}=fixture();player.update({playing:false,enabled:true});assert.equal(player.timer,null);
  player.request(360,180);assert.equal(player.timer,null);
  player.update({playing:true,enabled:true});player.request(360,180);assert(player.timer);
  player.update({playing:false,enabled:true});assert.equal(player.timer,null);player.reset();player.dispose();
});
test('other OSes do not install Windows hooks or create native controls',()=>{
  const window={};const player=new TaskbarPlayer(window,{}, {platform:'linux'});
  assert.deepEqual(player.update({title:'Track'}),{available:false});player.dispose();
});
