const fs=require('node:fs'),crypto=require('node:crypto');

function verifyInstaller(fd,{bytes,sha256}){
 if(!Number.isSafeInteger(bytes)||bytes<1||!/^[a-f0-9]{64}$/.test(sha256))throw Error('Invalid installer metadata');
 const stat=fs.fstatSync(fd);
 if(!stat.isFile()||stat.size!==bytes)throw Error('Installer size mismatch');
 const hash=crypto.createHash('sha256'),buffer=Buffer.allocUnsafe(256*1024);
 for(let position=0;position<bytes;){
  const length=fs.readSync(fd,buffer,0,Math.min(buffer.length,bytes-position),position);
  if(length===0)throw Error('Installer size mismatch');
  hash.update(buffer.subarray(0,length));position+=length;
 }
 if(fs.fstatSync(fd).size!==bytes)throw Error('Installer size mismatch');
 if(hash.digest('hex')!==sha256)throw Error('Installer checksum mismatch');
}

function runVerifiedInstaller(file,item,install){
 const fd=fs.openSync(file,'r');
 try{verifyInstaller(fd,item);return install();}finally{fs.closeSync(fd);}
}

module.exports={verifyInstaller,runVerifiedInstaller};
