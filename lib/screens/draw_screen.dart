import 'dart:async';

import 'package:flutter/material.dart';
import 'package:pocketbase/pocketbase.dart';

import '../api.dart';
import '../theme.dart';
import 'party_base.dart';

/// Палитра рисовалки (номер цвета уходит на сервер). 1 — белый: он же ластик.
const drawColors = [
  Color(0xFF14182E), Color(0xFFFFFFFF), Color(0xFFE53935), Color(0xFFFF9800), Color(0xFFFFEB3B),
  Color(0xFF43A047), Color(0xFF1E88E5), Color(0xFF8E24AA), Color(0xFF6D4C41), Color(0xFFFF80AB),
];
const drawWidths = [3.0, 7.0, 14.0, 28.0];

/// Штрих: цвет, толщина и точки в долях 0–1000 от ширины/высоты холста.
class DrawStroke {
  final int c, w;
  final List<int> p;
  const DrawStroke(this.c, this.w, this.p);

  Map<String, dynamic> toJson() => {'c': c, 'w': w, 'p': p};

  static List<DrawStroke> listFrom(Object? raw) => [
        if (raw is List)
          for (final s in raw.whereType<Map>())
            DrawStroke((s['c'] as num?)?.toInt() ?? 0, (s['w'] as num?)?.toInt() ?? 1,
                [for (final v in (s['p'] as List? ?? const [])) (v as num).toInt()]),
      ];
}

/// Прореживание: точки ближе [minDist] (в долях 0–1000) к предыдущей не нужны.
List<int> thinPoints(List<int> p, {int minDist = 6}) {
  if (p.length <= 4) return p;
  final out = <int>[p[0], p[1]];
  for (var i = 2; i + 1 < p.length; i += 2) {
    final dx = p[i] - out[out.length - 2], dy = p[i + 1] - out[out.length - 1];
    if (dx * dx + dy * dy >= minDist * minDist || i + 2 >= p.length) out.addAll([p[i], p[i + 1]]);
  }
  return out;
}

class DrawScreen extends StatefulWidget {
  const DrawScreen({super.key, required this.chatId, required this.title});
  final String chatId;
  final String title;

  @override
  State<DrawScreen> createState() => _DrawScreenState();
}

class _DrawScreenState extends State<DrawScreen> with PartyGame<DrawScreen> {
  @override
  String get collection => 'draw_games';
  @override
  String get prefix => '/api/wc/draw';
  @override
  String get chatId => widget.chatId;

  List<String> choices = [];
  String word = '';
  int color = 0, width = 1;
  final _local = <DrawStroke>[]; // ещё не отправленные штрихи
  final _inflight = <DrawStroke>[]; // отправлены, но сервер ещё не прислал их обратно
  List<int>? _current;
  Timer? _flush;
  final _guess = TextEditingController();
  int _secretFor = -1;

  String get drawer => game?.getStringValue('drawer') ?? '';
  bool get iDraw => drawer == me;

  @override
  void initState() {
    super.initState();
    startParty();
    _flush = Timer.periodic(const Duration(milliseconds: 450), (_) => _send());
  }

  @override
  void dispose() {
    _flush?.cancel();
    stopParty();
    _guess.dispose();
    super.dispose();
  }

  @override
  void onGameChanged(RecordModel? old) {
    if ((game?.data['strokes'] as List?)?.length != (old?.data['strokes'] as List?)?.length) _inflight.clear();
    final round = game?.getIntValue('round') ?? -1;
    final st = status;
    if (iDraw && (st == 'choosing' || st == 'drawing') && (round != _secretFor || (st == 'drawing' && word.isEmpty))) {
      _secretFor = round;
      unawaited(_loadSecret());
    }
    if (!iDraw) {
      choices = [];
      word = '';
    }
  }

  Future<void> _loadSecret() async {
    try {
      final res = await pb.send('/api/wc/draw/secret', query: {'game': game!.id});
      if (!mounted) return;
      setState(() {
        choices = [for (final c in (res['choices'] as List? ?? const [])) '$c'];
        word = '${res['word'] ?? ''}';
      });
    } catch (_) {}
  }

  // ───── рисование ─────

  void _start(Offset pos, Size size) {
    if (!iDraw || status != 'drawing') return;
    _current = [_nx(pos.dx, size.width), _nx(pos.dy, size.height)];
    setState(() {});
  }

  void _move(Offset pos, Size size) {
    final cur = _current;
    if (cur == null) return;
    cur.addAll([_nx(pos.dx, size.width), _nx(pos.dy, size.height)]);
    setState(() {});
  }

  void _end() {
    final cur = _current;
    _current = null;
    if (cur == null) return;
    if (cur.length == 2) cur.addAll([cur[0] + 1, cur[1] + 1]); // точка
    _local.add(DrawStroke(color, width, thinPoints(cur)));
    setState(() {});
  }

  int _nx(double v, double size) => (v / size * 1000).round().clamp(0, 1000);

  /// Отправляем готовые штрихи; длинный незаконченный штрих отправляем кусками, чтобы друзья видели сразу.
  Future<void> _send() async {
    final cur = _current;
    if (cur != null && cur.length >= 8) {
      _local.add(DrawStroke(color, width, thinPoints(List.of(cur))));
      _current = [cur[cur.length - 2], cur[cur.length - 1]];
    }
    if (_local.isEmpty || game == null) return;
    final batch = List<DrawStroke>.of(_local);
    _local.clear();
    _inflight.addAll(batch);
    final ok = await call('stroke', extra: {'strokes': [for (final s in batch) s.toJson()]}, quiet: true);
    if (!ok && mounted) {
      _inflight.clear();
      if (status == 'drawing') _local.insertAll(0, batch);
    }
  }

  Future<void> _clear() async {
    _local.clear();
    _inflight.clear();
    _current = null;
    await call('stroke', extra: {'clear': true, 'strokes': []});
  }

  Future<void> _sendGuess() async {
    final t = _guess.text.trim();
    if (t.isEmpty) return;
    _guess.clear();
    await call('guess', extra: {'text': t}, quiet: true);
  }

  // ───── экран ─────

  @override
  Widget build(BuildContext context) => Scaffold(
        appBar: AppBar(
          title: Text('🎨 Рисуй и угадывай · ${widget.title}', maxLines: 1, overflow: TextOverflow.ellipsis),
          actions: [
            if (game != null && isHost)
              PopupMenuButton<String>(
                onSelected: (v) => call('close'),
                itemBuilder: (_) => const [PopupMenuItem(value: 'close', child: Text('Закрыть игру'))],
              ),
          ],
        ),
        body: SafeArea(child: _body()),
      );

  Widget _body() {
    if (loading) return const Center(child: CircularProgressIndicator());
    if (error != null) return errorView();
    if (game == null) return _intro();
    return switch (status) {
      'lobby' => _lobby(),
      'choosing' || 'drawing' || 'reveal' => _round(),
      _ => _results(),
    };
  }

  Widget _intro() => ListView(padding: const EdgeInsets.all(20), children: [
        const Center(child: Text('🎨', style: TextStyle(fontSize: 72))),
        Center(child: Text('Рисуй и угадывай', style: W.h1)),
        const SizedBox(height: 10),
        Text('Один рисует слово, остальные угадывают в чате игры. Чем быстрее угадал — тем больше очков; '
            'художник получает очки за каждого угадавшего. Рисуют все по очереди, по два раза.', style: W.body),
        const SizedBox(height: 20),
        FilledButton.icon(onPressed: busy ? null : create, icon: const Icon(Icons.group_add), label: const Text('Создать игру и позвать группу')),
      ]);

  Widget _lobby() => ListView(padding: const EdgeInsets.all(16), children: [
        Text('Ждём игроков', style: W.h1),
        const SizedBox(height: 4),
        Text('Нужно минимум 2. Остальные в группе видят приглашение в чате.', style: W.small),
        const SizedBox(height: 12),
        playerChips(),
        const SizedBox(height: 16),
        lobbyControls(startLabel: 'Начать рисовать'),
        const SizedBox(height: 12),
        scoreTable(title: 'Прошлая игра'),
      ]);

  Widget _round() {
    final strokes = [...DrawStroke.listFrom(game!.data['strokes']), ..._inflight, ..._local];
    final guessed = {for (final g in (game!.data['guessed'] as List? ?? const [])) '$g'};
    final total = status == 'choosing' ? 15000 : (status == 'drawing' ? 80000 : 5000);
    final hint = game!.getStringValue('hint');
    final top = switch (status) {
      'choosing' => iDraw ? 'Выбери слово' : '${Api.I.nameOf(drawer)} выбирает слово…',
      'reveal' => 'Слово: ${game!.getStringValue('word_shown')}',
      _ => iDraw ? 'Рисуй: $word' : hint,
    };
    return LayoutBuilder(builder: (context, box) {
      final wide = box.maxWidth > 820;
      final canvas = _canvas(strokes);
      final side = _side(guessed);
      final header = Padding(
        padding: const EdgeInsets.fromLTRB(12, 8, 12, 4),
        child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
          Row(children: [
            Expanded(child: Text(top, style: W.h2.copyWith(letterSpacing: status == 'drawing' && !iDraw ? 3 : 0))),
            Text('Раунд ${game!.getIntValue('round')}/${game!.getIntValue('rounds')}', style: W.small),
          ]),
          const SizedBox(height: 4),
          timerBar(total),
        ]),
      );
      if (status == 'choosing' && iDraw) {
        return ListView(children: [
          header,
          Padding(
            padding: const EdgeInsets.all(16),
            child: Column(children: [
              for (final (i, c) in choices.indexed)
                Padding(
                  padding: const EdgeInsets.only(bottom: 10),
                  child: SizedBox(
                    width: double.infinity,
                    height: 54,
                    child: FilledButton(onPressed: busy ? null : () => call('choose', extra: {'index': i}), child: Text(c, style: const TextStyle(fontSize: 18))),
                  ),
                ),
              if (choices.isEmpty) const CircularProgressIndicator(),
            ]),
          ),
        ]);
      }
      if (wide) {
        return Column(children: [
          header,
          Expanded(
            child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Expanded(flex: 3, child: Padding(padding: const EdgeInsets.all(8), child: canvas)),
              SizedBox(width: 320, child: side),
            ]),
          ),
        ]);
      }
      return Column(children: [header, Padding(padding: const EdgeInsets.symmetric(horizontal: 8), child: canvas), Expanded(child: side)]);
    });
  }

  Widget _canvas(List<DrawStroke> strokes) {
    final cur = _current;
    return Column(mainAxisSize: MainAxisSize.min, children: [
      AspectRatio(
        aspectRatio: 4 / 3,
        child: LayoutBuilder(builder: (context, c) {
          final size = Size(c.maxWidth, c.maxHeight);
          return ClipRRect(
            borderRadius: BorderRadius.circular(12),
            child: GestureDetector(
              onPanStart: (d) => _start(d.localPosition, size),
              onPanUpdate: (d) => _move(d.localPosition, size),
              onPanEnd: (_) => _end(),
              child: CustomPaint(
                size: size,
                painter: _CanvasPainter([
                  ...strokes,
                  if (cur != null) DrawStroke(color, width, cur),
                ]),
              ),
            ),
          );
        }),
      ),
      if (iDraw && status == 'drawing')
        Padding(
          padding: const EdgeInsets.only(top: 6),
          child: Wrap(spacing: 6, runSpacing: 6, crossAxisAlignment: WrapCrossAlignment.center, children: [
            for (final (i, c) in drawColors.indexed)
              GestureDetector(
                onTap: () => setState(() => color = i),
                child: Container(
                  width: 30,
                  height: 30,
                  decoration: BoxDecoration(
                    color: c,
                    shape: BoxShape.circle,
                    border: Border.all(color: color == i ? W.ice : W.border, width: color == i ? 3 : 1),
                  ),
                  child: i == 1 ? const Icon(Icons.auto_fix_normal, size: 16, color: Colors.black54) : null,
                ),
              ),
            const SizedBox(width: 6),
            for (final (i, w) in drawWidths.indexed)
              ChoiceChip(
                label: Container(width: w.clamp(4.0, 18.0).toDouble(), height: w.clamp(4.0, 18.0).toDouble(), decoration: BoxDecoration(color: W.text, shape: BoxShape.circle)),
                selected: width == i,
                onSelected: (_) => setState(() => width = i),
              ),
            IconButton(onPressed: busy ? null : _clear, icon: const Icon(Icons.delete_sweep_outlined), tooltip: 'Стереть всё'),
          ]),
        ),
    ]);
  }

  Widget _side(Set<String> guessed) {
    final feed = (game!.data['feed'] as List? ?? const []).whereType<Map>().toList();
    final canGuess = status == 'drawing' && !iDraw && inGame && !guessed.contains(me);
    return Column(children: [
      Padding(
        padding: const EdgeInsets.all(8),
        child: playerChips(marked: guessed, special: drawer, specialLabel: '✏️'),
      ),
      Expanded(
        child: ListView(
          reverse: true,
          padding: const EdgeInsets.symmetric(horizontal: 12),
          children: [
            for (final f in feed.reversed)
              Padding(
                padding: const EdgeInsets.symmetric(vertical: 2),
                child: f['sys'] != null
                    ? Text('${f['sys']}', style: W.body.copyWith(color: W.warn, fontWeight: FontWeight.w700))
                    : f['ok'] == true
                        ? Text('✅ ${Api.I.nameOf('${f['u']}')} угадал(а)!', style: W.body.copyWith(color: W.good))
                        : Text('${Api.I.nameOf('${f['u']}')}: ${f['t']}', style: W.body),
              ),
          ],
        ),
      ),
      if (canGuess)
        Padding(
          padding: const EdgeInsets.all(8),
          child: Row(children: [
            Expanded(
              child: TextField(
                controller: _guess,
                autofocus: true,
                textInputAction: TextInputAction.send,
                onSubmitted: (_) => _sendGuess(),
                decoration: const InputDecoration(hintText: 'Твой вариант…'),
              ),
            ),
            IconButton(onPressed: _sendGuess, icon: const Icon(Icons.send)),
          ]),
        )
      else if (status == 'drawing' && guessed.contains(me))
        Padding(padding: const EdgeInsets.all(12), child: Text('Ты угадал(а)! Ждём остальных.', style: W.body.copyWith(color: W.good))),
    ]);
  }

  Widget _results() => ListView(padding: const EdgeInsets.all(16), children: [
        const Center(child: Text('🏆', style: TextStyle(fontSize: 64))),
        Center(child: Text('Игра окончена', style: W.h1)),
        const SizedBox(height: 12),
        scoreTable(),
        const SizedBox(height: 12),
        if (isHost)
          FilledButton.icon(onPressed: busy || players.length < 2 ? null : () => call('start'), icon: const Icon(Icons.replay), label: const Text('Ещё раз'))
        else if (!inGame)
          FilledButton.icon(onPressed: busy ? null : () => call('join'), icon: const Icon(Icons.login), label: const Text('Играю!')),
        if (inGame) TextButton(onPressed: busy ? null : () => call('leave'), child: const Text('Выйти из игры')),
      ]);
}

class _CanvasPainter extends CustomPainter {
  final List<DrawStroke> strokes;
  _CanvasPainter(this.strokes);

  @override
  void paint(Canvas canvas, Size size) {
    canvas.drawRect(Offset.zero & size, Paint()..color = Colors.white);
    for (final s in strokes) {
      if (s.p.length < 2) continue;
      final paint = Paint()
        ..color = drawColors[s.c.clamp(0, drawColors.length - 1)]
        ..strokeWidth = drawWidths[s.w.clamp(0, drawWidths.length - 1)] * size.width / 600
        ..strokeCap = StrokeCap.round
        ..strokeJoin = StrokeJoin.round
        ..style = PaintingStyle.stroke;
      final path = Path()..moveTo(s.p[0] * size.width / 1000, s.p[1] * size.height / 1000);
      for (var i = 2; i + 1 < s.p.length; i += 2) {
        path.lineTo(s.p[i] * size.width / 1000, s.p[i + 1] * size.height / 1000);
      }
      canvas.drawPath(path, paint);
    }
  }

  @override
  bool shouldRepaint(_CanvasPainter old) => true;
}
