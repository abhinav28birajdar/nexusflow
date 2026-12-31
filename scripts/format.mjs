import {execFileSync} from 'node:child_process'
const dirty=execFileSync('gofmt',['-l','cmd','internal','migrations'],{encoding:'utf8'})
if(dirty){console.error(dirty);process.exitCode=1}
