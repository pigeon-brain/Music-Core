const versionPattern=/^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/;
function newer(a,b){
 if(!versionPattern.test(a)||!versionPattern.test(b))return false;
 const aa=a.split('.').map(Number),bb=b.split('.').map(Number);
 for(let i=0;i<3;i++)if(aa[i]!==bb[i])return aa[i]>bb[i];return false;
}
function candidate(feed,platform,current){
 if(!feed||typeof feed!=='object'||feed.published!==true||!newer(feed.version,current))throw Error('설치할 새 버전을 확인하세요.');
 const row=feed.installers?.[platform];
 const expected=platform==='windows'?`MusicCore-${feed.version}-Setup-x64.exe`:`MusicCore-${feed.version}-x64.AppImage`;
 if(!row||row.name!==expected||!Number.isSafeInteger(row.bytes)||row.bytes<=0||row.bytes>1_000_000_000||! /^[a-f0-9]{64}$/.test(row.sha256)||typeof row.sha512!=='string'||Buffer.from(row.sha512,'base64').length!==64||Buffer.from(row.sha512,'base64').toString('base64')!==row.sha512)throw Error('설치 파일 검증 정보를 확인하세요.');
 return Object.freeze({version:feed.version,name:row.name,bytes:row.bytes,sha256:row.sha256,sha512:row.sha512});
}
function fileURL(origin,row){
 const base=new URL(origin);if(base.protocol!=='https:'||base.username||base.password||base.search||base.hash)throw Error('업데이트에는 HTTPS 서버 연결이 필요합니다.');
 return new URL(`/api/player-updates/files/${row.version}/${row.name}`,base);
}
module.exports={candidate,fileURL,newer};
