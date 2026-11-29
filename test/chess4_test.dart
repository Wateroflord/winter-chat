import 'package:flutter_test/flutter_test.dart';
import 'package:winter_chat/chess4_notify.dart';
import 'package:winter_chat/widgets/chess4_card.dart';

void main() {
  test('«твой ход»: только мой ход, не смотрю на доску, один раз на ход', () {
    Map game(String id, int seq, int turn, {List<String> watching = const [], String status = 'playing'}) => {
          'id': id,
          'seq': seq,
          'status': status,
          'watching': watching,
          'seats': [
            {'u': 'me', 'name': 'Стас', 'bot': -1},
            {'u': 'vova', 'name': 'Вова', 'bot': -1},
            {'u': '', 'name': 'Бот: средний', 'bot': 1},
            {'u': '', 'name': 'Бот: средний', 'bot': 1},
          ],
          'state': {'turn': turn, 'turnAt': 1000, 'moves': [1, 2, 3, 4], 'clocks': [60000, 60000, 60000, 60000]},
        };
    final list = Chess4Notify.due([
      game('a', 5, 0),
      game('b', 7, 1),
      game('c', 3, 0, watching: ['me']),
      game('d', 9, 0, status: 'done'),
    ], 'me', {}, 21000);
    expect(list.map((e) => e.key), ['a:5']);
    expect(list.first.body, contains('Вова'));
    expect(list.first.body, contains('0:40'));
    expect(Chess4Notify.due([game('a', 5, 0)], 'me', {'a:5'}, 21000), isEmpty);
    expect(Chess4Notify.due([game('a', 5, 0)], 'me', {}, 2000), isEmpty); // только что сходили — ждём
  });

  test('карточка позиции разбирает код', () {
    // Код из КБЖУ: начальная позиция без фигур, ход синих.
    const code = 'WC4POS:eyJtIjowLCJ2IjowLCJ0IjoxLCJvIjpbXSwicCI6WzMsMCwwLDBdLCJjIjowLCJiIjoiMXJLMTU4In0';
    final p = Chess4Pos.parse('глянь: $code')!;
    expect(p.turn, 1);
    expect(p.teams, isFalse);
    expect(p.points.first, 3);
    expect(p.cells.length, 1);
    expect(p.cells.values.first, (0, 6));
    expect(Chess4Pos.parse('нет кода'), isNull);
    expect(Chess4InviteCard.matches('Зову! WC4GAME:abc123'), isTrue);
    expect(Chess4InviteCard.matches('Турнир WC4TOURN:xyz'), isTrue);
  });
}
