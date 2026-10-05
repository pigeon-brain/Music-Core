const test=require('node:test'),assert=require('node:assert/strict'),{EventEmitter}=require('node:events');
const {TaskbarPlayer}=require('../taskbar-player.cjs');
function fixture({register=()=>true,configure=()=>0,restore=()=>{}}={}){
  const window=new EventEmitter();window.webContents=new EventEmitter();window.events=[];window.destroyed=false;window.hooks=new Map();
  Object.assign(window,{isDestroyed:()=>window.destroyed,getNativeWindowHandle:()=>Buffer.alloc(8),
    setThumbarButtons:buttons=>{window.buttonCalls=(window.buttonCalls||0)+1;const accepted=register();if(accepted)window.buttons=buttons;return accepted;},setThumbnailToolTip:title=>{window.tooltip=title;},
    hookWindowMessage:(id,callback)=>window.hooks.set(id,callback)});
  window.webContents.send=(...values)=>window.events.push(values);
  const calls=[];const adapter={toolbarMessage:()=>0xc123,restoreToolbar:()=>{calls.push(['restoreToolbar']);restore();return 0;},configure:(...args)=>{calls.push(['configure',...args]);return configure();},invalidate:()=>{calls.push(['invalidate']);return 0;},bitmap:(...args)=>{calls.push(['bitmap',...args]);return 0;}};
  const player=new TaskbarPlayer(window,{createFromPath:p=>p},{platform:'win32',adapter});return{window,calls,player};
}
test('thumbnail controls dispatch existing transport commands and disable on busy/reset',()=>{
  const {window,player}=fixture();
  assert(window.buttons.every(b=>b.flags.includes('disabled')));
  player.update({title:'Track',artist:'Artist',key:'one',playing:true,enabled:true});
  assert.equal(window.tooltip,'Track — Artist');assert.equal(window.buttons[1].tooltip,'일시정지');
  for(const button of window.buttons)button.click();
  assert.equal(window.buttons.length,3);
  assert.deepEqual(window.events.map(e=>e[1]),['previous','pause','next']);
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
test('failed shell registration retries the latest playback state without another renderer update',t=>{
  t.mock.timers.enable({apis:['setTimeout']});
  let ready=false;
  const {window,player}=fixture({register:()=>ready});
  assert(player.buttonTimer);assert.equal(window.buttons,undefined);
  assert.deepEqual(player.update({title:'Track',playing:true,enabled:true}),{available:false});
  ready=true;t.mock.timers.tick(100);
  assert.equal(window.buttons[1].tooltip,'일시정지');assert.deepEqual(window.buttons[1].flags,[]);
  window.buttons[1].click();assert.deepEqual(window.events.at(-1),['music-core-taskbar-command','pause']);
  assert.equal(player.buttonTimer,null);assert.equal(player.buttonsAvailable,true);
  player.dispose();
});
test('ready, show, restore and page reload refresh controls; reset keeps them disabled',()=>{
  const {window,player}=fixture();player.update({title:'Track',playing:true,enabled:true});
  for(const event of ['ready-to-show','show','restore','did-finish-load']){
    window.buttons=undefined;(event==='did-finish-load'?window.webContents:window).emit(event);
    assert.equal(window.buttons[1].tooltip,'일시정지');assert(window.buttons.every(button=>button.flags.length===0));
  }
  window.webContents.emit('render-process-gone');window.webContents.emit('did-finish-load');
  assert(window.buttons.every(button=>button.flags.includes('disabled')));
  const count=window.buttonCalls;window.emit('closed');window.emit('show');window.webContents.emit('did-finish-load');
  assert.equal(window.buttonCalls,count);assert.equal(player.buttonTimer,null);
});
test('shell retries are bounded, restart on readiness, and stop on close',t=>{
  t.mock.timers.enable({apis:['setTimeout']});
  const {window,player}=fixture({register:()=>false});
  for(const delay of [100,250,500,1000,2000])t.mock.timers.tick(delay);
  assert.equal(window.buttonCalls,6);assert.equal(player.buttonTimer,null);
  window.emit('ready-to-show');assert.equal(window.buttonCalls,7);assert(player.buttonTimer);
  window.emit('closed');t.mock.timers.runAll();assert.equal(window.buttonCalls,7);assert.equal(player.buttonTimer,null);
});
test('transport remains available without a DWM card and stale toggle callbacks use current playback state',t=>{
  t.mock.timers.enable({apis:['setTimeout']});
  let ready=true;
  const {window,player}=fixture({configure:()=>-1,register:()=>ready});
  assert.deepEqual(player.update({playing:true,enabled:true}),{available:true});assert.equal(player.active,false);
  const installedToggle=window.buttons[1];ready=false;player.update({playing:false,enabled:true});
  installedToggle.click();assert.deepEqual(window.events.at(-1),['music-core-taskbar-command','play']);
  player.dispose();
});
test('window shell recreation resets a failed Add state before updating latest buttons',t=>{
  t.mock.timers.enable({apis:['setTimeout']});
  // Model Electron 44: failed Add still marks added=true. Update cannot repair
  // the absent shell toolbar until its own registration is reset.
  let surface=false,added=false;
  const {window,player,calls}=fixture({register:()=>{const ok=surface&&!added;added=true;return ok;},restore:()=>{added=false;}});
  assert.equal(player.buttonsAvailable,false);
  surface=true;player.update({title:'Track',playing:false,enabled:true});
  t.mock.timers.tick(100);assert.equal(player.buttonsAvailable,false);
  window.hooks.get(0xc123)();window.hooks.get(0xc123)();
  player.update({title:'Latest',playing:true,enabled:true});
  t.mock.timers.tick(100);
  assert.equal(calls.filter(c=>c[0]==='restoreToolbar').length,1);
  assert.equal(player.buttonsAvailable,true);assert.equal(window.buttons.length,3);
  assert.equal(window.buttons[1].tooltip,'일시정지');
  window.buttons[1].click();assert.deepEqual(window.events.at(-1),['music-core-taskbar-command','pause']);
  player.dispose();
});
test('closed window cancels pending shell recovery',t=>{
  t.mock.timers.enable({apis:['setTimeout']});
  const {window,player,calls}=fixture();window.hooks.get(0xc123)();window.emit('closed');
  t.mock.timers.runAll();assert.equal(calls.filter(c=>c[0]==='restoreToolbar').length,0);
  assert.equal(player.shellTimer,null);
});
