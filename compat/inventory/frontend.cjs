// Resolve every request in the pinned client AST; a new unhandled call must fail.
const fs = require('node:fs');
const {execFileSync} = require('node:child_process');
const ts = require(require.resolve('typescript', {paths: [process.cwd()+'/frontend']}));
const inventory = JSON.parse(fs.readFileSync(process.argv[2], 'utf8'));
const source = '54cfa889b39df37f710630618f6f5ef505065155';
const git = (...args) => execFileSync('git', args, {encoding:'utf8'});
const files = git('ls-tree','-r','--name-only',source,'frontend/src/api').trim().split('\n');
const rows=[];
for(const file of files){
  const ast=ts.createSourceFile(file,git('show',source+':'+file),ts.ScriptTarget.Latest,true);
  const constants=new Map();
  function path(n){
    if(!n) return null;
    if(ts.isStringLiteralLike(n)) return n.text;
    if(ts.isTemplateExpression(n)) return n.head.text+n.templateSpans.map(s=>'{}'+s.literal.text).join('');
    if(ts.isSpreadElement(n)||ts.isAsExpression(n)) return path(n.expression);
    if(ts.isArrayLiteralExpression(n)) return path(n.elements[0]);
    if(ts.isIdentifier(n)) return constants.get(n.text);
    if(ts.isCallExpression(n)&&n.expression.getText(ast)==='appPath') return path(n.arguments[0]);
    return null;
  }
  function add(n,method,p){
    const line=1+ast.getLineAndCharacterOfPosition(n.getStart(ast)).line;
    if(!p) throw Error(`unresolved ${file}:${line}: ${n.getText(ast)}`);
    p=p.split('?')[0];
    const candidates=inventory.http.filter(r=>r.method===method && r.path.replace(/\{[^}]+\}/g,'{}')===p);
    if(candidates.length!==1) throw Error(`unmatched ${file}:${line}: ${method} ${p}`);
    const r=candidates[0];rows.push({file,line,method,path:r.path,milestone:r.milestone});
  }
  function visit(n){
    if(ts.isVariableDeclaration(n)&&n.initializer){const p=path(n.initializer);if(p)constants.set(n.name.getText(ast),p);}
    if(ts.isCallExpression(n)){
      const fn=n.expression.getText(ast);
      if(fn==='apiClient.request'){
        if(n.arguments[0]?.getText(ast)!=='originalConfig') throw Error('new dynamic request');
        rows.push({file,line:1+ast.getLineAndCharacterOfPosition(n.getStart(ast)).line,method:'RETRY',path:'original authenticated request',milestone:'M4'});
      }else if(/^apiClient\.(get|put|post|delete|patch|head|options)$/.test(fn)) add(n,fn.split('.')[1].toUpperCase(),path(n.arguments[0]));
      else if(fn==='fetch') {
        if(n.arguments[1] && !ts.isObjectLiteralExpression(n.arguments[1])) throw Error('unresolved fetch options');
        const method=n.arguments[1]?.properties.find(p=>p.name?.getText(ast)==='method');
        add(n,method?path(method.initializer):'GET',path(n.arguments[0]));
      }
    }
    if(ts.isBinaryExpression(n)&&n.left.getText(ast)==='window.location.href' && ts.isCallExpression(n.right)) add(n,'GET',path(n.right));
    ts.forEachChild(n,visit);
  }
  visit(ast);
}
if(!rows.length) throw Error('empty inventory');
console.log(JSON.stringify({...inventory,frontend:rows},null,2));
