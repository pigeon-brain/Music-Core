const {test}=require('node:test');const assert=require('node:assert/strict');const {EventEmitter}=require('node:events');const {ScreenAwake}=require('../screen-awake.cjs');
test('screen blocker is reused and released on hide, minimize, navigation, crash and close',()=>{
  const window=new EventEmitter();window.webContents=new EventEmitter();window.isDestroyed=()=>false;window.isVisible=()=>true;window.isMinimized=()=>false;
  const ids=new Set(),power={start:type=>{assert.equal(type,'prevent-display-sleep');const id=ids.size+1;ids.add(id);return id;},stop:id=>{assert.ok(ids.delete(id));}};
  const adapter=new ScreenAwake(window,power);adapter.set(true);adapter.set(true);assert.equal(ids.size,1);
  for(const event of ['hide','minimize','closed']){window.emit(event);assert.equal(ids.size,0);adapter.set(true);}
  window.webContents.emit('did-start-navigation',null,'x',true,true);assert.equal(ids.size,1);
  window.webContents.emit('did-start-navigation',null,'x',false,true);assert.equal(ids.size,0);adapter.set(true);
  window.webContents.emit('render-process-gone');assert.equal(ids.size,0);adapter.set(false);assert.throws(()=>adapter.set('true'));
});
