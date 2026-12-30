"""Optional local-only Janome analyzer. One JSON document on stdin and stdout."""
from functools import lru_cache
import json
import sys

@lru_cache(maxsize=1)
def tokenizer():
    try:
        from janome.tokenizer import Tokenizer
        return Tokenizer(mmap=True)
    except ImportError:
        return None


def conjugation(token, suffix):
    """Only annotate a verb if its dictionary class and observed spelling agree."""
    if suffix not in ('て','で','た','だ') or not token.part_of_speech.startswith('動詞,'):
        return
    base=token.base_form
    if not base or base=='*':
        return
    stem=base[:-1]
    group=token.infl_type
    past=suffix in 'ただ'
    form='た形' if past else 'て形'
    shown=token.surface+suffix
    plain='た' if past else 'て'
    voiced='だ' if past else 'で'
    if group.startswith('五段'):
        ending=base[-1]
        if ending in 'むぶぬ':
            change='ん'+voiced
            rule='五段动词词尾む・ぶ・ぬ→'+change+'（拨音便，'+plain+'浊化为'+voiced+'）。是标准活用，不是口语省略。'
            rule+='同类例词：'+('遊ぶ→遊ん' if base=='読む' else '読む→読ん')+voiced+'。'
        elif ending in 'うつる':
            change='っ'+plain
            rule='五段动词词尾う・つ・る→'+change+'（促音便）。'
        elif ending=='く' and '促音便' in group:
            change='っ'+plain
            rule='五段动词的特殊促音便，く→'+change+'。'
        elif ending in 'くぐ':
            change='い'+(plain if ending=='く' else voiced)
            rule='五段动词词尾'+ending+'→'+change+'（イ音便）。'
        elif ending=='す':
            change='し'+plain
            rule='五段动词词尾す→'+change+'。'
        else:
            return
    elif group.startswith('一段') and base.endswith('る'):
        change=plain
        rule='一段动词去掉词尾る，再接'+plain+'。'
    elif group.startswith('サ変') and base=='する':
        stem,change='', 'し'+plain
        rule='サ变动词する→'+change+'。'
    elif group.startswith('カ変') and base in ('くる','来る'):
        stem,change='', ('き' if base=='くる' else '来')+plain
        rule='カ变动词くる→き'+plain+'。'
    else:
        return
    if stem+change==shown:
        return dict(base=base,form=form,word=shown,rule=rule)


def morphology(prefix,focus,after):
    parser = tokenizer()
    if not parser:
        return (),()
    text=prefix+focus+after
    cursor=0
    output=[]
    forms=[]
    tokens=list(parser.tokenize(text))
    for index,token in enumerate(tokens):
        start=text.find(token.surface,cursor)
        if start<0:
            continue
        cursor=start+len(token.surface)
        if start>=len(prefix)+len(focus):
            break
        if index+1<len(tokens) and cursor>=len(prefix) and len(forms)<4:
            next_word=tokens[index+1].surface
            if text.startswith(next_word,cursor):
                observed=conjugation(token,next_word)
                if observed and observed not in forms:
                    forms.append(observed)
        if cursor<=len(prefix):
            continue
        major,minor,*_ = token.part_of_speech.split(',')
        form = token.infl_form
        word = token.surface
        # Isolated POS guesses such as そう as a noun add noise. A
        # continuative stem before そう can also have several dictionary
        # entries (降り may come from 降る or 降りる). Keep the surface.
        if major in ('記号','フィラー','助詞','副詞','連体詞','接続詞') or word=='そう':
            continue
        if (major=='動詞' and form=='連用形' and index+1<len(tokens)
                and tokens[index+1].surface=='そう'):
            continue
        if minor=='形容動詞語幹':
            part = '形容動詞語幹'
        elif word=='な' and token.base_form=='だ' and form=='体言接続':
            part = '助動詞・原形だ・体言接続'
        elif major=='名詞' and minor=='非自立':
            part = '名詞・非自立'
        elif major=='名詞':
            continue
        else:
            part = major
            if token.base_form not in (word,'*'):
                part += '・原形'+token.base_form
            if form not in ('*','基本形'):
                part += '・'+form
        if len(output)<32:
            output.append(word+'〔'+part+'〕')
    return tuple(output),tuple(forms)

if __name__ == '__main__':
    if '--serve' in sys.argv[1:]:
        for line in sys.stdin:
            line = line.strip()
            if not line:
                continue
            args = json.loads(line)
            h, f = morphology(*args)
            sys.stdout.write(json.dumps(dict(hints=h, forms=f), ensure_ascii=False, separators=(',', ':')) + '\n')
            sys.stdout.flush()
    else:
        args = json.load(sys.stdin)
        h, f = morphology(*args)
        json.dump(dict(hints=h, forms=f), sys.stdout, ensure_ascii=False)
