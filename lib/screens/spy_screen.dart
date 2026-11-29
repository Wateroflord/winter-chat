import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:pocketbase/pocketbase.dart';

import '../api.dart';
import '../theme.dart';
import '../widgets/avatar.dart';
import 'chat_screen.dart' show confirm;

/// «Шпион» — пати-игра в группе. Все, кроме одного, знают локацию; шпион — нет.
/// По очереди задаёте друг другу вопросы, потом голосуете, кто шпион.
class SpyScreen extends StatefulWidget {
  const SpyScreen({super.key, required this.chatId, required this.title});
  final String chatId;
  final String title;

  @override
  State<SpyScreen> createState() => _SpyScreenState();
}

class _SpyScreenState extends State<SpyScreen> {
  PocketBase get _pb => Api.I.pb;
  String get _me => Api.I.myId;

  RecordModel? game;
  Map<String, dynamic> card = {};
  bool loading = true, busy = false, showCard = false;
  String? error;
  int minutes = 8;
  UnsubscribeFunc? _unsub;
  Timer? _clock;
  int _cardRound = -1;
  String _cardStatus = '';
  bool _ticked = false;

  /// Шпион вычёркивает локации, которые точно не подходят (только у себя).
  final Set<String> crossed = {};

  @override
  void initState() {
    super.initState();
    _load();
    _live();
    _clock = Timer.periodic(const Duration(seconds: 1), (_) => _onSecond());
  }

  @override
  void dispose() {
    _clock?.cancel();
    final u = _unsub;
    if (u != null) unawaited(u().catchError((_) {}));
    super.dispose();
  }

  String get status => game?.getStringValue('status') ?? '';
  List<String> get players => game?.getListValue<String>('players') ?? const [];
  bool get isHost => game?.getStringValue('host') == _me;
  bool get inGame => players.contains(_me);

  Future<void> _live() async {
    try {
      _unsub = await _pb.collection('spy_games').subscribe('*', (e) {
        final r = e.record;
        if (r == null || r.getStringValue('chat') != widget.chatId) return;
        if (e.action == 'delete') {
          if (mounted) setState(() => game = null);
          return;
        }
        if (mounted) setState(() => game = r);
        _maybeCard();
      });
    } catch (_) {}
  }

  Future<void> _load() async {
    try {
      final list = await _pb.collection('spy_games').getList(perPage: 1, filter: 'chat = "${widget.chatId}"');
      game = list.items.isEmpty ? null : list.items.first;
      error = null;
      await _maybeCard(force: true);
    } on ClientException catch (e) {
      error = e.statusCode == 404 ? 'На сервере нет «Шпиона» — обнови Winter Chat Server через Winter Hub.' : Api.errorText(e);
    } catch (e) {
      error = Api.errorText(e);
    }
    if (mounted) setState(() => loading = false);
  }

  /// Карточку (локация/роль) берём заново, когда начался новый раунд или сменился статус.
  Future<void> _maybeCard({bool force = false}) async {
    final g = game;
    if (g == null) return;
    final round = g.getIntValue('round');
    final st = g.getStringValue('status');
    if (!force && round == _cardRound && st == _cardStatus) return;
    if (round != _cardRound) {
      crossed.clear();
      showCard = false;
      _ticked = false;
    }
    _cardRound = round;
    _cardStatus = st;
    try {
      final res = await _pb.send('/api/wc/spy/card', query: {'game': g.id});
      if (mounted) setState(() => card = Map<String, dynamic>.from(res as Map));
    } catch (_) {}
  }

  void _onSecond() {
    if (!mounted || game == null) return;
    if (status == 'playing') {
      final left = game!.getIntValue('ends') - DateTime.now().millisecondsSinceEpoch;
      if (left <= 0 && !_ticked) {
        _ticked = true;
        unawaited(_call('tick', quiet: true));
      }
      setState(() {});
    }
  }

  Future<void> _call(String action, {Map<String, dynamic> extra = const {}, bool quiet = false}) async {
    final g = game;
    if (g == null) return;
    setState(() => busy = true);
    try {
      await _pb.send('/api/wc/spy/$action', method: 'POST', body: {'game': g.id, ...extra});
      final fresh = await _pb.collection('spy_games').getOne(g.id).catchError((_) => g);
      game = fresh;
      await _maybeCard(force: true);
    } catch (e) {
      if (e is ClientException && e.statusCode == 404 && action == 'close') {
        game = null;
      } else if (!quiet && mounted) {
        toast(context, Api.errorText(e));
      }
    }
    if (mounted) setState(() => busy = false);
  }

  Future<void> _create() async {
    setState(() => busy = true);
    try {
      await _pb.send('/api/wc/spy/create', method: 'POST', body: {'chat': widget.chatId, 'minutes': minutes});
      await _load();
    } on ClientException catch (e) {
      if (mounted) toast(context, e.statusCode == 404 ? 'Обнови Winter Chat Server через Winter Hub — в старом нет «Шпиона».' : Api.errorText(e));
    } catch (e) {
      if (mounted) toast(context, Api.errorText(e));
    }
    if (mounted) setState(() => busy = false);
  }

  Future<void> _vote(String target) async {
    if (!await confirm(context, 'Голосуем?', '${Api.I.nameOf(target)} — шпион? Когда проголосуют все, раунд закончится.')) return;
    await _call('vote', extra: {'target': target});
  }

  Future<void> _guess() async {
    final locs = (card['locations'] as List? ?? const []).cast<String>();
    final picked = await showModalBottomSheet<String>(
      context: context,
      isScrollControlled: true,
      builder: (c) => SafeArea(
        child: SizedBox(
          height: MediaQuery.of(c).size.height * 0.75,
          child: Column(children: [
            Padding(
              padding: const EdgeInsets.all(16),
              child: Text('Где мы? Ошибёшься — проиграешь.', style: W.h2),
            ),
            Expanded(
              child: ListView(children: [
                for (final l in locs)
                  ListTile(
                    title: Text(l, style: crossed.contains(l) ? W.small.copyWith(decoration: TextDecoration.lineThrough) : W.body),
                    onTap: () => Navigator.pop(c, l),
                  ),
              ]),
            ),
          ]),
        ),
      ),
    );
    if (picked == null || !mounted) return;
    if (!await confirm(context, '«$picked»?', 'Это окончательный ответ — раунд сразу закончится.')) return;
    await _call('guess', extra: {'location': picked});
  }

  @override
  Widget build(BuildContext context) => Scaffold(
        appBar: AppBar(
          title: Text('🕵️ Шпион · ${widget.title}', maxLines: 1, overflow: TextOverflow.ellipsis),
          actions: [
            IconButton(onPressed: _rules, icon: const Icon(Icons.help_outline), tooltip: 'Правила'),
            if (game != null && isHost)
              PopupMenuButton<String>(
                onSelected: (v) async {
                  if (v == 'close' && await confirm(context, 'Закрыть игру?', 'Счёт обнулится, игра пропадёт у всех.')) {
                    await _call('close');
                  }
                },
                itemBuilder: (_) => const [PopupMenuItem(value: 'close', child: Text('Закрыть игру'))],
              ),
          ],
        ),
        body: SafeArea(child: _body()),
      );

  Widget _body() {
    if (loading) return const Center(child: CircularProgressIndicator());
    if (error != null) {
      return Center(
        child: Padding(
          padding: const EdgeInsets.all(20),
          child: Column(mainAxisSize: MainAxisSize.min, children: [
            Text(error!, style: W.body, textAlign: TextAlign.center),
            const SizedBox(height: 10),
            OutlinedButton(onPressed: _load, child: const Text('Повторить')),
          ]),
        ),
      );
    }
    final g = game;
    if (g == null) return _intro();
    return switch (status) {
      'lobby' => _lobby(),
      'playing' || 'voting' => inGame ? _round() : _watching(),
      _ => _results(),
    };
  }

  // ───────────── нет игры ─────────────

  Widget _intro() => ListView(padding: const EdgeInsets.all(20), children: [
        const Center(child: Text('🕵️', style: TextStyle(fontSize: 72))),
        const SizedBox(height: 8),
        Center(child: Text('Шпион', style: W.h1)),
        const SizedBox(height: 12),
        Text(
          'Все, кроме одного, знают, где вы находитесь. Шпион — нет. Задавайте друг другу вопросы о месте '
          '(лучше в голосовом), чтобы вычислить шпиона, а шпион пусть угадает локацию и не выдаст себя.',
          style: W.body,
        ),
        const SizedBox(height: 8),
        Text('От 3 до 12 игроков. Удобнее всего — в голосовой комнате группы.', style: W.small),
        const SizedBox(height: 18),
        _minutesPicker(),
        const SizedBox(height: 18),
        SizedBox(
          height: 52,
          child: FilledButton.icon(
            onPressed: busy ? null : _create,
            icon: const Icon(Icons.group_add),
            label: const Text('Создать игру и позвать группу'),
          ),
        ),
      ]);

  Widget _minutesPicker() => Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Text('Длина раунда', style: W.h2),
        const SizedBox(height: 8),
        Wrap(spacing: 8, runSpacing: 8, children: [
          for (final m in const [5, 8, 10, 15])
            ChoiceChip(label: Text('$m мин'), selected: minutes == m, onSelected: (_) => setState(() => minutes = m)),
        ]),
      ]);

  // ───────────── лобби ─────────────

  Widget _lobby() {
    final enough = players.length >= 3;
    return ListView(padding: const EdgeInsets.all(16), children: [
      Text('Ждём игроков', style: W.h1),
      const SizedBox(height: 4),
      Text('Нужно минимум 3. Остальные в группе видят приглашение в чате.', style: W.small),
      const SizedBox(height: 12),
      ..._playerTiles(),
      const SizedBox(height: 16),
      if (!inGame)
        SizedBox(
          height: 52,
          child: FilledButton.icon(onPressed: busy ? null : () => _call('join'), icon: const Icon(Icons.login), label: const Text('Играю!')),
        ),
      if (inGame && isHost) ...[
        _minutesPicker(),
        const SizedBox(height: 14),
        SizedBox(
          height: 52,
          child: FilledButton.icon(
            onPressed: busy || !enough ? null : () => _call('start', extra: {'minutes': minutes}),
            icon: const Icon(Icons.play_arrow),
            label: Text(enough ? 'Начать раунд' : 'Нужно ещё ${3 - players.length}'),
          ),
        ),
      ],
      if (inGame && !isHost) Center(child: Text('Начнёт ${Api.I.nameOf(game!.getStringValue('host'))}', style: W.small)),
      if (inGame) ...[
        const SizedBox(height: 8),
        TextButton(onPressed: busy ? null : () => _call('leave'), child: const Text('Выйти из игры')),
      ],
      const SizedBox(height: 12),
      _scores(),
    ]);
  }

  List<Widget> _playerTiles({bool voting = false}) {
    final voted = (game?.data['voted'] as List? ?? const []).map((e) => '$e').toSet();
    final myVote = card['myVote']?.toString() ?? '';
    final first = game?.getStringValue('first') ?? '';
    final st = status;
    return [
      for (final p in players)
        Card(
          margin: const EdgeInsets.only(bottom: 6),
          child: ListTile(
            leading: UserAvatar(p, size: 36),
            title: Text(p == _me ? '${Api.I.nameOf(p)} (ты)' : Api.I.nameOf(p)),
            subtitle: (st == 'playing' || st == 'voting')
                ? Text(
                    [
                      if (p == first && st == 'playing') 'спрашивает первым',
                      if (voted.contains(p)) 'проголосовал ✓',
                      if (p == myVote) 'твой голос',
                    ].join(' · '),
                    style: W.small,
                  )
                : (p == game?.getStringValue('host') ? Text('создал игру', style: W.small) : null),
            trailing: voting && p != _me
                ? OutlinedButton(
                    onPressed: busy ? null : () => _vote(p),
                    child: Text(p == myVote ? 'Голос ✓' : 'Шпион!'),
                  )
                : null,
          ),
        ),
    ];
  }

  // ───────────── раунд ─────────────

  Widget _round() {
    final spy = card['spy'] == true;
    final voting = status == 'voting';
    final left = ((game!.getIntValue('ends') - DateTime.now().millisecondsSinceEpoch) / 1000).ceil();
    final locs = (card['locations'] as List? ?? const []).cast<String>();
    final votedN = (game?.data['voted'] as List? ?? const []).length;

    return ListView(padding: const EdgeInsets.all(16), children: [
      // Карточка — закрыта, пока не нажмёшь (чтобы сосед не подсмотрел).
      GestureDetector(
        onTap: () {
          HapticFeedback.selectionClick();
          setState(() => showCard = !showCard);
        },
        child: AnimatedContainer(
          duration: const Duration(milliseconds: 200),
          padding: const EdgeInsets.all(20),
          decoration: BoxDecoration(
            color: showCard ? (spy ? W.bad.withValues(alpha: 0.18) : W.ice.withValues(alpha: 0.14)) : W.surface2,
            borderRadius: BorderRadius.circular(18),
            border: Border.all(color: showCard ? (spy ? W.bad : W.ice) : W.border, width: 1.5),
          ),
          child: Column(children: [
            if (!showCard) ...[
              const Text('🂠', style: TextStyle(fontSize: 48)),
              Text('Нажми, чтобы посмотреть свою карточку', style: W.body, textAlign: TextAlign.center),
            ] else if (card['playing'] != true) ...[
              const CircularProgressIndicator(),
            ] else if (spy) ...[
              const Text('🕵️', style: TextStyle(fontSize: 48)),
              Text('Ты — шпион', style: W.h1.copyWith(color: W.bad)),
              const SizedBox(height: 6),
              Text('Слушай вопросы, пойми, где все, и не выдай себя. Знаешь локацию — жми «Я знаю, где мы».',
                  style: W.small, textAlign: TextAlign.center),
            ] else ...[
              Text('Локация', style: W.small),
              Text('${card['location']}', style: W.h1, textAlign: TextAlign.center),
              const SizedBox(height: 6),
              Text('Твоя роль: ${card['role']}', style: W.h2.copyWith(color: W.ice), textAlign: TextAlign.center),
              const SizedBox(height: 6),
              Text('Шпион не знает, где вы. Не называй локацию прямо!', style: W.small, textAlign: TextAlign.center),
            ],
            if (showCard) ...[
              const SizedBox(height: 8),
              Text('нажми, чтобы спрятать', style: W.small),
            ],
          ]),
        ),
      ),
      const SizedBox(height: 14),
      if (!voting)
        Row(children: [
          Icon(Icons.timer_outlined, color: left <= 60 ? W.warn : W.muted),
          const SizedBox(width: 6),
          Text(left > 0 ? '${left ~/ 60}:${(left % 60).toString().padLeft(2, '0')}' : 'Время вышло', style: W.h2),
          const Spacer(),
          Text('Первым спрашивает ${Api.I.nameOf(game!.getStringValue('first'))}', style: W.small),
        ])
      else
        Container(
          padding: const EdgeInsets.all(12),
          decoration: BoxDecoration(color: W.warn.withValues(alpha: 0.15), borderRadius: BorderRadius.circular(12)),
          child: Text('🗳 Голосование! Кто шпион? Проголосовали $votedN из ${players.length}.', style: W.body),
        ),
      const SizedBox(height: 10),
      Text(voting ? 'Выбери, кто шпион' : 'Игроки — можно начать голосование в любой момент', style: W.small),
      const SizedBox(height: 6),
      ..._playerTiles(voting: true),
      if (voting && isHost)
        TextButton(
          onPressed: busy ? null : () => _call('tally'),
          child: const Text('Подвести итог сейчас (если кто-то не голосует)'),
        ),
      if (spy) ...[
        const SizedBox(height: 10),
        SizedBox(
          height: 52,
          child: FilledButton.icon(
            style: FilledButton.styleFrom(backgroundColor: W.bad),
            onPressed: busy ? null : _guess,
            icon: const Icon(Icons.place),
            label: const Text('Я знаю, где мы!'),
          ),
        ),
      ],
      const SizedBox(height: 16),
      Text('Все локации${spy ? ' — нажми, чтобы вычеркнуть' : ''}', style: W.h2),
      const SizedBox(height: 8),
      Wrap(spacing: 6, runSpacing: 6, children: [
        for (final l in locs)
          InkWell(
            borderRadius: BorderRadius.circular(10),
            onTap: spy ? () => setState(() => crossed.contains(l) ? crossed.remove(l) : crossed.add(l)) : null,
            child: Container(
              padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 6),
              decoration: BoxDecoration(
                color: !spy && showCard && l == card['location'] ? W.ice.withValues(alpha: 0.25) : W.surface2,
                borderRadius: BorderRadius.circular(10),
                border: Border.all(color: W.border),
              ),
              child: Text(
                l,
                style: crossed.contains(l)
                    ? W.small.copyWith(decoration: TextDecoration.lineThrough)
                    : W.body.copyWith(fontSize: 13),
              ),
            ),
          ),
      ]),
    ]);
  }

  Widget _watching() => ListView(padding: const EdgeInsets.all(20), children: [
        const Center(child: Text('🍿', style: TextStyle(fontSize: 64))),
        Center(child: Text('Идёт раунд', style: W.h1)),
        const SizedBox(height: 6),
        Text('Ты присоединишься к следующему: когда раунд закончится, нажми «Играю!».', style: W.body, textAlign: TextAlign.center),
        const SizedBox(height: 14),
        ..._playerTiles(),
      ]);

  // ───────────── итог ─────────────

  Widget _results() {
    final res = Map<String, dynamic>.from(game?.data['result'] as Map? ?? const {});
    final winner = res['winner']?.toString() ?? '';
    final spyId = res['spy']?.toString() ?? '';
    final loc = res['location']?.toString() ?? '';
    final why = switch (res['why']?.toString()) {
      'guessed' => 'Шпион угадал локацию.',
      'wrong_guess' => 'Шпион ошибся: назвал «${res['guess']}».',
      'caught' => 'Шпиона вычислили голосованием!',
      'wrong' => 'Выгнали не того: ${Api.I.nameOf('${res['chosen']}')} был мирным.',
      'tie' => 'Голоса разделились — шпион ускользнул.',
      'spy_left' => 'Шпион вышел из игры.',
      'few' => 'Осталось меньше 3 игроков — раунд остановлен.',
      _ => '',
    };
    final votes = Map<String, dynamic>.from(res['votes'] as Map? ?? const {});
    final iWon = winner == 'spy' ? spyId == _me : (winner == 'civ' && spyId != _me && players.contains(_me));
    return ListView(padding: const EdgeInsets.all(16), children: [
      Center(child: Text(winner == 'spy' ? '🕵️' : (winner == 'civ' ? '🎉' : '🤷'), style: const TextStyle(fontSize: 64))),
      Center(
        child: Text(
          winner == 'spy' ? 'Шпион победил' : (winner == 'civ' ? 'Мирные победили' : 'Раунд остановлен'),
          style: W.h1,
        ),
      ),
      if (winner.isNotEmpty && players.contains(_me))
        Center(child: Text(iWon ? 'Ты в команде победителей!' : 'В этот раз не повезло', style: W.small)),
      const SizedBox(height: 10),
      Center(child: Text(why, style: W.body, textAlign: TextAlign.center)),
      const SizedBox(height: 14),
      Card(
        child: Padding(
          padding: const EdgeInsets.all(14),
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            if (spyId.isNotEmpty)
              Row(children: [
                UserAvatar(spyId, size: 32),
                const SizedBox(width: 10),
                Expanded(child: Text('Шпион: ${Api.I.nameOf(spyId)}', style: W.h2)),
              ]),
            const SizedBox(height: 8),
            Text('Локация: $loc', style: W.body),
            if (votes.isNotEmpty) ...[
              const SizedBox(height: 8),
              Text('Голоса', style: W.small),
              for (final v in votes.entries) Text('${Api.I.nameOf(v.key)} → ${Api.I.nameOf('${v.value}')}', style: W.body),
            ],
          ]),
        ),
      ),
      const SizedBox(height: 14),
      if (isHost)
        SizedBox(
          height: 52,
          child: FilledButton.icon(
            onPressed: busy || players.length < 3 ? null : () => _call('start'),
            icon: const Icon(Icons.replay),
            label: Text(players.length < 3 ? 'Нужно 3 игрока' : 'Ещё раунд'),
          ),
        )
      else if (!inGame)
        SizedBox(
          height: 52,
          child: FilledButton.icon(onPressed: busy ? null : () => _call('join'), icon: const Icon(Icons.login), label: const Text('Играю!')),
        )
      else
        Center(child: Text('Следующий раунд начнёт ${Api.I.nameOf(game!.getStringValue('host'))}', style: W.small)),
      if (inGame) TextButton(onPressed: busy ? null : () => _call('leave'), child: const Text('Выйти из игры')),
      const SizedBox(height: 8),
      _scores(),
    ]);
  }

  Widget _scores() {
    final raw = Map<String, dynamic>.from(game?.data['scores'] as Map? ?? const {});
    if (raw.isEmpty) return const SizedBox.shrink();
    final rows = raw.entries.map((e) => (e.key, (e.value as num?)?.toInt() ?? 0)).toList()..sort((a, b) => b.$2.compareTo(a.$2));
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(14),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text('Счёт (шпион +2, мирные +1)', style: W.h2),
          const SizedBox(height: 6),
          for (final (i, r) in rows.indexed)
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 2),
              child: Row(children: [
                SizedBox(width: 26, child: Text(i == 0 ? '👑' : '${i + 1}.', style: W.body)),
                Expanded(child: Text(Api.I.nameOf(r.$1), style: W.body)),
                Text('${r.$2}', style: W.h2),
              ]),
            ),
        ]),
      ),
    );
  }

  void _rules() => showModalBottomSheet(
        context: context,
        isScrollControlled: true,
        builder: (c) => SafeArea(
          child: Padding(
            padding: const EdgeInsets.all(20),
            child: Column(mainAxisSize: MainAxisSize.min, crossAxisAlignment: CrossAxisAlignment.start, children: [
              Text('Как играть', style: W.h2),
              const SizedBox(height: 8),
              Text(
                '1. Каждый смотрит свою карточку. У всех одна локация и разные роли, у шпиона — «Ты шпион».\n'
                '2. Первый игрок задаёт вопрос любому другому: «Часто тут бываешь?», «Что на тебе надето?». '
                'Ответивший спрашивает следующего.\n'
                '3. Отвечай так, чтобы свои поняли, что ты знаешь место, но шпион не догадался.\n'
                '4. В любой момент можно нажать «Шпион!» напротив подозреваемого — начнётся голосование. '
                'Когда проголосуют все, раунд закончится.\n'
                '5. Шпион может в любой момент нажать «Я знаю, где мы!» и назвать локацию.\n\n'
                'Шпион побеждает, если угадал локацию или если выгнали не того (+2 очка). '
                'Мирные — если вычислили шпиона или он ошибся с локацией (+1 каждому).',
                style: W.body,
              ),
            ]),
          ),
        ),
      );
}
