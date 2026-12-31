import assert from 'node:assert/strict'
const p=process.env.NF_LAB==='1'?18080:8080
for(const [port,path,code] of [[p+2,'/ready',200],[p+1,'/',200],[p+1,'/api/v1/routes',401],[p,'/metrics',404],[p,'/api/v1/auth/me',404]]){
 const res=await fetch('http://127.0.0.1:'+port+path)
 assert.equal(res.status,code,path)
}
console.log('Ready, private administration and public isolation confirmed')
