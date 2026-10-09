const crypto=require('node:crypto'),fs=require('node:fs'),path=require('node:path');
const publicKey=fs.readFileSync(path.join(__dirname,'player-update-ed25519.pub'),'utf8');
function verifyManifest(bytes,signature,key=publicKey){
 if(typeof signature!=='string'||! /^[A-Za-z0-9+/]{86}==$/.test(signature))throw Error('업데이트 서명을 확인하지 못했습니다.');
 if(!crypto.verify(null,bytes,key,Buffer.from(signature,'base64')))throw Error('업데이트 정보가 변조되었거나 다른 배포자의 서명입니다.');
}
module.exports={verifyManifest};
